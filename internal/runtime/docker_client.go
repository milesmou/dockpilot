package runtime

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DockerClient is a minimal, zero-dependency HTTP client for the Docker Engine API
// over a Unix domain socket or TCP endpoint.
type DockerClient struct {
	baseURL string
	http    *http.Client
}

func NewDockerClient(dockerHost string) *DockerClient {
	dockerHost = strings.TrimSpace(dockerHost)
	if dockerHost == "" {
		dockerHost = "unix:///var/run/docker.sock"
	}

	transport := &http.Transport{
		MaxIdleConns:        16,
		IdleConnTimeout:     30 * time.Second,
		DisableCompression:  false,
		ResponseHeaderTimeout: 120 * time.Second,
	}

	baseURL := "http://docker"
	if strings.HasPrefix(dockerHost, "unix://") {
		sockPath := strings.TrimPrefix(dockerHost, "unix://")
		transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sockPath)
		}
	} else {
		baseURL = strings.TrimRight(strings.Replace(dockerHost, "tcp://", "http://", 1), "/")
	}

	return &DockerClient{
		baseURL: baseURL,
		http: &http.Client{
			Transport: transport,
		},
	}
}

func (c *DockerClient) do(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, r)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.http.Do(req)
}

func (c *DockerClient) Ping(ctx context.Context) error {
	resp, err := c.do(ctx, http.MethodGet, "/_ping", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("docker ping failed: status %d", resp.StatusCode)
	}
	return nil
}

func (c *DockerClient) EnsureNetwork(ctx context.Context, name string) error {
	resp, err := c.do(ctx, http.MethodGet, "/networks/"+url.PathEscape(name), nil)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	payload := map[string]any{
		"Name":           name,
		"CheckDuplicate": true,
		"Driver":         "bridge",
	}
	resp2, err := c.do(ctx, http.MethodPost, "/networks/create", payload)
	if err != nil {
		return err
	}
	defer resp2.Body.Close()
	if resp2.StatusCode >= 300 && resp2.StatusCode != http.StatusConflict {
		msg, _ := io.ReadAll(io.LimitReader(resp2.Body, 2048))
		return fmt.Errorf("create network %s: %d %s", name, resp2.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

func (c *DockerClient) PullImage(ctx context.Context, image string) error {
	q := url.Values{}
	q.Set("fromImage", image)
	resp, err := c.do(ctx, http.MethodPost, "/images/create?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("pull image %s: %d %s", image, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	// Docker streams JSON lines; check if any error line appeared.
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var evt struct {
			Error string `json:"error"`
		}
		if json.Unmarshal([]byte(line), &evt) == nil && evt.Error != "" {
			return fmt.Errorf("pull image %s: %s", image, evt.Error)
		}
	}
	return nil
}

// TagImage tags a pulled mirror image back to its canonical original repo:tag.
func (c *DockerClient) TagImage(ctx context.Context, sourceRef, targetRef string) error {
	repo, tag := SplitRepoAndTag(targetRef)
	if repo == "" || tag == "" {
		return nil
	}
	q := url.Values{}
	q.Set("repo", repo)
	q.Set("tag", tag)
	resp, err := c.do(ctx, http.MethodPost, "/images/"+url.PathEscape(sourceRef)+"/tag?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("tag image %s -> %s: %d %s", sourceRef, targetRef, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

func (c *DockerClient) ImageExists(ctx context.Context, image string) (bool, error) {
	resp, err := c.do(ctx, http.MethodGet, "/images/"+url.PathEscape(image)+"/json", nil)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return true, nil
	}
	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	return false, fmt.Errorf("inspect image %s: %d %s", image, resp.StatusCode, strings.TrimSpace(string(msg)))
}

func (c *DockerClient) ListImages(ctx context.Context) ([]ImageSummary, error) {
	resp, err := c.do(ctx, http.MethodGet, "/images/json", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, fmt.Errorf("list images: %d %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	var raw []struct {
		ID       string   `json:"Id"`
		RepoTags []string `json:"RepoTags"`
		Size     int64    `json:"Size"`
		Created  int64    `json:"Created"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, err
	}
	out := make([]ImageSummary, 0, len(raw))
	for _, img := range raw {
		shortID := strings.TrimPrefix(img.ID, "sha256:")
		if len(shortID) > 12 {
			shortID = shortID[:12]
		}
		tags := make([]string, 0, len(img.RepoTags))
		for _, t := range img.RepoTags {
			if t != "" && t != "<none>:<none>" {
				tags = append(tags, t)
			}
		}
		out = append(out, ImageSummary{
			ID:        shortID,
			RepoTags:  tags,
			SizeMB:    float64(img.Size) / (1024 * 1024),
			CreatedAt: time.Unix(img.Created, 0).UTC(),
		})
	}
	return out, nil
}

// LoadImage streams a .tar or .tar.gz Docker image archive directly into Docker Engine (`POST /images/load`).
func (c *DockerClient) LoadImage(ctx context.Context, r io.Reader) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/images/load?quiet=false", r)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-tar")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("load image: %d %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var loaded []string
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var evt struct {
			Stream string `json:"stream"`
			Error  string `json:"error"`
		}
		if json.Unmarshal([]byte(line), &evt) != nil {
			continue
		}
		if evt.Error != "" {
			return nil, fmt.Errorf("load image failed: %s", evt.Error)
		}
		s := strings.TrimSpace(evt.Stream)
		if strings.HasPrefix(s, "Loaded image:") {
			loaded = append(loaded, strings.TrimSpace(strings.TrimPrefix(s, "Loaded image:")))
		} else if strings.HasPrefix(s, "Loaded image ID:") {
			loaded = append(loaded, strings.TrimSpace(strings.TrimPrefix(s, "Loaded image ID:")))
		}
	}
	return loaded, nil
}

func (c *DockerClient) RemoveImage(ctx context.Context, imageRef string, force bool) error {
	path := fmt.Sprintf("/images/%s?force=%t", url.PathEscape(imageRef), force)
	resp, err := c.do(ctx, http.MethodDelete, path, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("remove image %s: %d %s", imageRef, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

func (c *DockerClient) PruneImages(ctx context.Context) (PruneResult, error) {
	resp, err := c.do(ctx, http.MethodPost, "/images/prune", nil)
	if err != nil {
		return PruneResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return PruneResult{}, fmt.Errorf("prune images: %d %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	var raw struct {
		ImagesDeleted  []any `json:"ImagesDeleted"`
		SpaceReclaimed int64 `json:"SpaceReclaimed"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return PruneResult{}, err
	}
	return PruneResult{
		ImagesDeleted:  len(raw.ImagesDeleted),
		SpaceReclaimed: float64(raw.SpaceReclaimed) / (1024 * 1024),
	}, nil
}

func (c *DockerClient) RemoveContainer(ctx context.Context, nameOrID string, force bool) error {
	path := fmt.Sprintf("/containers/%s?force=%t", url.PathEscape(nameOrID), force)
	resp, err := c.do(ctx, http.MethodDelete, path, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("remove container %s: %d %s", nameOrID, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

type CreateContainerOpts struct {
	Name    string
	Image   string
	Env     []string
	Labels  map[string]string
	Network string
	Aliases []string
}

func (c *DockerClient) CreateAndStartContainer(ctx context.Context, opts CreateContainerOpts) (string, error) {
	payload := map[string]any{
		"Image":  opts.Image,
		"Env":    opts.Env,
		"Labels": opts.Labels,
		"HostConfig": map[string]any{
			"RestartPolicy": map[string]any{
				"Name": "unless-stopped",
			},
			"NetworkMode": opts.Network,
		},
		"NetworkingConfig": map[string]any{
			"EndpointsConfig": map[string]any{
				opts.Network: map[string]any{
					"Aliases": opts.Aliases,
				},
			},
		},
	}

	resp, err := c.do(ctx, http.MethodPost, "/containers/create?name="+url.QueryEscape(opts.Name), payload)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("create container %s: %d %s", opts.Name, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var created struct {
		ID string `json:"Id"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		return "", err
	}

	resp2, err := c.do(ctx, http.MethodPost, "/containers/"+created.ID+"/start", nil)
	if err != nil {
		return "", err
	}
	defer resp2.Body.Close()
	if resp2.StatusCode >= 300 && resp2.StatusCode != http.StatusNotModified {
		msg, _ := io.ReadAll(io.LimitReader(resp2.Body, 2048))
		return "", fmt.Errorf("start container %s: %d %s", opts.Name, resp2.StatusCode, strings.TrimSpace(string(msg)))
	}
	return created.ID, nil
}

func (c *DockerClient) RestartContainer(ctx context.Context, nameOrID string) error {
	resp, err := c.do(ctx, http.MethodPost, "/containers/"+url.PathEscape(nameOrID)+"/restart?t=10", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("restart container %s: %d %s", nameOrID, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

type dockerInspectResp struct {
	ID           string `json:"Id"`
	Name         string `json:"Name"`
	RestartCount int    `json:"RestartCount"`
	Config       struct {
		Image  string            `json:"Image"`
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	State struct {
		Status    string `json:"Status"`
		Running   bool   `json:"Running"`
		OOMKilled bool   `json:"OOMKilled"`
		ExitCode  int    `json:"ExitCode"`
		StartedAt string `json:"StartedAt"`
	} `json:"State"`
	NetworkSettings struct {
		Networks map[string]struct {
			IPAddress string `json:"IPAddress"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
}

func (c *DockerClient) InspectContainer(ctx context.Context, nameOrID, network string) (*ContainerSummary, error) {
	resp, err := c.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(nameOrID)+"/json", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, fmt.Errorf("inspect container %s: %d %s", nameOrID, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	var raw dockerInspectResp
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, err
	}
	startedAt, _ := time.Parse(time.RFC3339Nano, raw.State.StartedAt)
	ip := ""
	if netCfg, ok := raw.NetworkSettings.Networks[network]; ok {
		ip = netCfg.IPAddress
	} else {
		for _, n := range raw.NetworkSettings.Networks {
			if n.IPAddress != "" {
				ip = n.IPAddress
				break
			}
		}
	}
	shortID := raw.ID
	if len(shortID) > 12 {
		shortID = shortID[:12]
	}
	return &ContainerSummary{
		ID:           shortID,
		Name:         strings.TrimPrefix(raw.Name, "/"),
		AppName:      raw.Config.Labels["dockpilot.app"],
		Image:        raw.Config.Image,
		State:        raw.State.Status,
		StatusText:   raw.State.Status,
		ExitCode:     raw.State.ExitCode,
		OOMKilled:    raw.State.OOMKilled,
		RestartCount: raw.RestartCount,
		IPAddress:    ip,
		StartedAt:    startedAt,
	}, nil
}

func (c *DockerClient) ListContainersByLabel(ctx context.Context, label, network string) ([]ContainerSummary, error) {
	filters, _ := json.Marshal(map[string][]string{"label": {label}})
	q := url.Values{}
	q.Set("all", "true")
	q.Set("filters", string(filters))
	resp, err := c.do(ctx, http.MethodGet, "/containers/json?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, fmt.Errorf("list containers: %d %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}

	var items []struct {
		ID     string            `json:"Id"`
		Names  []string          `json:"Names"`
		Image  string            `json:"Image"`
		State  string            `json:"State"`
		Status string            `json:"Status"`
		Labels map[string]string `json:"Labels"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&items); err != nil {
		return nil, err
	}
	out := make([]ContainerSummary, 0, len(items))
	for _, it := range items {
		insp, err := c.InspectContainer(ctx, it.ID, network)
		if err == nil && insp != nil {
			insp.StatusText = it.Status
			out = append(out, *insp)
			continue
		}
		name := ""
		if len(it.Names) > 0 {
			name = strings.TrimPrefix(it.Names[0], "/")
		}
		shortID := it.ID
		if len(shortID) > 12 {
			shortID = shortID[:12]
		}
		out = append(out, ContainerSummary{
			ID:         shortID,
			Name:       name,
			AppName:    it.Labels["dockpilot.app"],
			Image:      it.Image,
			State:      it.State,
			StatusText: it.Status,
		})
	}
	return out, nil
}

func (c *DockerClient) ContainerLogs(ctx context.Context, nameOrID string, tail int) (string, error) {
	if tail <= 0 {
		tail = 100
	}
	path := fmt.Sprintf("/containers/%s/logs?stdout=true&stderr=true&timestamps=true&tail=%s", url.PathEscape(nameOrID), strconv.Itoa(tail))
	resp, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("logs %s: %d %s", nameOrID, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return demuxDockerStream(raw), nil
}

func (c *DockerClient) Exec(ctx context.Context, containerName string, cmd []string) (string, error) {
	createPayload := map[string]any{
		"AttachStdout": true,
		"AttachStderr": true,
		"Cmd":          cmd,
	}
	resp, err := c.do(ctx, http.MethodPost, "/containers/"+url.PathEscape(containerName)+"/exec", createPayload)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("create exec in %s: %d %s", containerName, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var execObj struct {
		ID string `json:"Id"`
	}
	if err := json.Unmarshal(body, &execObj); err != nil {
		return "", err
	}

	resp2, err := c.do(ctx, http.MethodPost, "/exec/"+execObj.ID+"/start", map[string]any{"Detach": false, "Tty": false})
	if err != nil {
		return "", err
	}
	defer resp2.Body.Close()
	rawOut, _ := io.ReadAll(io.LimitReader(resp2.Body, 256*1024))
	output := strings.TrimSpace(demuxDockerStream(rawOut))

	// Check exec exit code
	resp3, err := c.do(ctx, http.MethodGet, "/exec/"+execObj.ID+"/json", nil)
	if err == nil {
		defer resp3.Body.Close()
		var status struct {
			ExitCode int `json:"ExitCode"`
		}
		if json.NewDecoder(resp3.Body).Decode(&status) == nil && status.ExitCode != 0 {
			return output, fmt.Errorf("exec exited with code %d: %s", status.ExitCode, output)
		}
	}
	return output, nil
}

// demuxDockerStream strips Docker's 8-byte multiplexed header frames when present.
func demuxDockerStream(data []byte) string {
	if len(data) < 8 {
		return string(data)
	}
	// Check if first frame looks like Docker multiplexed stream header: stream type 1 (stdout) or 2 (stderr) and bytes 1..3 == 0.
	if (data[0] != 1 && data[0] != 2) || data[1] != 0 || data[2] != 0 || data[3] != 0 {
		return string(data)
	}
	var out bytes.Buffer
	for len(data) >= 8 {
		streamType := data[0]
		if (streamType != 1 && streamType != 2 && streamType != 0) || data[1] != 0 || data[2] != 0 || data[3] != 0 {
			out.Write(data)
			break
		}
		size := int(binary.BigEndian.Uint32(data[4:8]))
		data = data[8:]
		if size > len(data) {
			out.Write(data)
			break
		}
		out.Write(data[:size])
		data = data[size:]
	}
	return out.String()
}
