package runtime

import (
	"strings"
)

// MirrorConfig controls mainland China registry mirror rewriting for image pulls.
type MirrorConfig struct {
	DockerHubMirrors []string
	GHCRMirror       string
}

type MirrorConfigProvider func() MirrorConfig

func DefaultChinaMirrors() MirrorConfig {
	return MirrorConfig{
		DockerHubMirrors: []string{
			"docker.1ms.run",
			"docker.m.daocloud.io",
			"docker.xuanyuan.me",
		},
		GHCRMirror: "ghcr.m.daocloud.io",
	}
}

// BuildPullCandidates returns an ordered list of image references to try pulling.
// Mainland China mirrors are prioritized first, with the original upstream image kept last as fallback.
// Private/domestic registries (e.g. registry.cn-hangzhou.aliyuncs.com, localhost:5000) are not rewritten.
func BuildPullCandidates(original string, cfg MirrorConfig) []string {
	orig := strings.TrimSpace(original)
	if orig == "" {
		return nil
	}

	registry, remainder := splitRegistry(orig)
	var candidates []string
	seen := make(map[string]bool)
	add := func(ref string) {
		ref = strings.TrimSpace(ref)
		if ref != "" && !seen[ref] {
			seen[ref] = true
			candidates = append(candidates, ref)
		}
	}

	switch registry {
	case "", "docker.io", "index.docker.io", "registry-1.docker.io":
		// Docker Hub image -> try configured mainland mirrors first
		path := remainder
		if !strings.Contains(path, "/") {
			path = "library/" + path
		}
		for _, m := range cfg.DockerHubMirrors {
			host := cleanMirrorHost(m)
			if host == "" {
				continue
			}
			add(host + "/" + path)
		}
		add(orig)

	case "ghcr.io":
		if host := cleanMirrorHost(cfg.GHCRMirror); host != "" {
			add(host + "/" + remainder)
		}
		add(orig)

	default:
		// Custom, domestic (Aliyun ACR / Tencent CCR), or already-mirrored registry -> pull directly
		add(orig)
	}

	return candidates
}

// SplitRepoAndTag splits an image ref into (repo, tag) suitable for Docker's POST /images/{src}/tag API.
// Digest references (@sha256:...) return empty tag.
func SplitRepoAndTag(image string) (repo, tag string) {
	image = strings.TrimSpace(image)
	if idx := strings.Index(image, "@"); idx >= 0 {
		return image[:idx], ""
	}
	lastSlash := strings.LastIndex(image, "/")
	lastColon := strings.LastIndex(image, ":")
	if lastColon > lastSlash {
		return image[:lastColon], image[lastColon+1:]
	}
	return image, "latest"
}

func splitRegistry(ref string) (registry, remainder string) {
	slashIdx := strings.Index(ref, "/")
	if slashIdx < 0 {
		return "", ref
	}
	first := ref[:slashIdx]
	if strings.Contains(first, ".") || strings.Contains(first, ":") || first == "localhost" {
		return strings.ToLower(first), ref[slashIdx+1:]
	}
	return "", ref
}

func cleanMirrorHost(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimRight(s, "/")
	return s
}
