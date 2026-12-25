package runtime

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestBuildPullCandidates(t *testing.T) {
	cfg := DefaultChinaMirrors()

	cases := []struct {
		name  string
		image string
		want  []string
	}{
		{
			name:  "docker hub official short name",
			image: "redis:7-alpine",
			want: []string{
				"docker.1ms.run/library/redis:7-alpine",
				"docker.m.daocloud.io/library/redis:7-alpine",
				"docker.xuanyuan.me/library/redis:7-alpine",
				"redis:7-alpine",
			},
		},
		{
			name:  "docker hub user image",
			image: "bitnami/postgresql:16",
			want: []string{
				"docker.1ms.run/bitnami/postgresql:16",
				"docker.m.daocloud.io/bitnami/postgresql:16",
				"docker.xuanyuan.me/bitnami/postgresql:16",
				"bitnami/postgresql:16",
			},
		},
		{
			name:  "ghcr image",
			image: "ghcr.io/milesmou/orders:v1.2.0",
			want: []string{
				"ghcr.m.daocloud.io/milesmou/orders:v1.2.0",
				"ghcr.io/milesmou/orders:v1.2.0",
			},
		},
		{
			name:  "aliyun domestic registry untouched",
			image: "registry.cn-hangzhou.aliyuncs.com/myorg/api:v1",
			want:  []string{"registry.cn-hangzhou.aliyuncs.com/myorg/api:v1"},
		},
		{
			name:  "localhost registry untouched",
			image: "localhost:5000/my-api:dev",
			want:  []string{"localhost:5000/my-api:dev"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := BuildPullCandidates(tc.image, cfg)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("BuildPullCandidates(%q)\ngot : %v\nwant: %v", tc.image, got, tc.want)
			}
		})
	}
}

func TestSplitRepoAndTag(t *testing.T) {
	tests := []struct {
		in       string
		wantRepo string
		wantTag  string
	}{
		{"redis:7-alpine", "redis", "7-alpine"},
		{"nginx", "nginx", "latest"},
		{"localhost:5000/app:v2", "localhost:5000/app", "v2"},
		{"localhost:5000/app", "localhost:5000/app", "latest"},
		{"ghcr.io/org/api@sha256:abcdef", "ghcr.io/org/api", ""},
	}
	for _, tc := range tests {
		r, tag := SplitRepoAndTag(tc.in)
		if r != tc.wantRepo || tag != tc.wantTag {
			t.Fatalf("SplitRepoAndTag(%q) = (%q, %q), want (%q, %q)", tc.in, r, tag, tc.wantRepo, tc.wantTag)
		}
	}
}

func TestPullWithMirrorsFallbackAndRetag(t *testing.T) {
	var pulled []string
	var taggedRepo, taggedTag string
	var removedRef string

	fakeDocker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/images/create":
			img := r.URL.Query().Get("fromImage")
			pulled = append(pulled, img)
			if strings.HasPrefix(img, "docker.1ms.run/") {
				// Simulate first mirror failing
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"message":"mirror timeout"}`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"Pull complete"}` + "\n"))

		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/tag"):
			taggedRepo = r.URL.Query().Get("repo")
			taggedTag = r.URL.Query().Get("tag")
			w.WriteHeader(http.StatusCreated)

		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/images/"):
			removedRef = strings.TrimPrefix(r.URL.Path, "/images/")
			w.WriteHeader(http.StatusOK)

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fakeDocker.Close()

	rt := NewDockerRuntime(fakeDocker.URL, "dockpilot_net")
	if err := rt.pullWithMirrors(context.Background(), "redis:7-alpine"); err != nil {
		t.Fatalf("pullWithMirrors failed: %v", err)
	}

	if len(pulled) != 2 || pulled[0] != "docker.1ms.run/library/redis:7-alpine" || pulled[1] != "docker.m.daocloud.io/library/redis:7-alpine" {
		t.Fatalf("unexpected pull fallback order: %v", pulled)
	}
	if taggedRepo != "redis" || taggedTag != "7-alpine" {
		t.Fatalf("expected retag to redis:7-alpine, got %s:%s", taggedRepo, taggedTag)
	}
	if removedRef == "" {
		t.Fatalf("expected temporary mirror tag alias to be cleaned up")
	}
}
