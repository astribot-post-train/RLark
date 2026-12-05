package stationops

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"

	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
)

const nodesPath = "/api/v1/rlinf.io/v1alpha1/nodes"

type ReadRoutes struct {
	Targets KubernetesTargets
}

type stationView struct {
	Metadata struct {
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
		UID       string `json:"uid,omitempty"`
	} `json:"metadata"`
	Spec struct {
		ClusterID string `json:"clusterID"`
		NodeUID   string `json:"nodeUID"`
	} `json:"spec"`
	Status struct {
		Node struct {
			State         string `json:"state"`
			PowerState    string `json:"powerState,omitempty"`
			ControlsReady bool   `json:"controlsReady"`
			HoldReady     bool   `json:"holdReady"`
			RestartReady  bool   `json:"restartReady"`
		} `json:"node"`
	} `json:"status"`
}

type member struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Namespace string `json:"agentNamespace"`
}

func (h ReadRoutes) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/clusters", h.clusters)
	mux.HandleFunc("GET /api/v1/site-nodes", h.stations)
	mux.HandleFunc("GET /api/v1/station/stations", h.stations)
	mux.HandleFunc("GET /api/v1/station/summary", h.summary)
	mux.HandleFunc("GET /api/v1/station/stations/{name}/body-state", h.body)
	mux.HandleFunc("GET "+nodesPath, h.stations)
	mux.HandleFunc("GET "+nodesPath+"/{name}", h.node)
	mux.HandleFunc("GET "+nodesPath+"/{name}/cameras", h.camera)
	mux.HandleFunc("GET "+nodesPath+"/{name}/cameras/{view}", h.camera)
	mux.HandleFunc("GET "+nodesPath+"/{name}/cameras/{view}/stream", h.camera)
}

func (h ReadRoutes) members(ctx context.Context) ([]member, error) {
	if h.Targets.Management == nil {
		return nil, errors.New("station management client unavailable")
	}
	scope, err := ReadMemberScope(ctx, h.Targets.Scope)
	if err != nil {
		return nil, err
	}
	clusters, err := h.Targets.Management.Resource(clusterGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	if clusters.GetContinue() != "" {
		return nil, errors.New("station cluster ownership list is incomplete")
	}
	owners := make(map[string]int)
	for i := range clusters.Items {
		owners[text(&clusters.Items[i], "spec", "agentNamespace")]++
	}
	result := make([]member, 0, len(clusters.Items))
	for i := range clusters.Items {
		cluster := &clusters.Items[i]
		namespace := text(cluster, "spec", "agentNamespace")
		delisted, _, err := unstructured.NestedBool(cluster.Object, "spec", "delisted")
		if namespace == "" || owners[namespace] != 1 || err != nil || delisted || cluster.GetDeletionTimestamp() != nil {
			continue
		}
		id := cluster.GetName()
		if !scope.Allows(id, string(cluster.GetUID())) {
			continue
		}
		name := text(cluster, "spec", "displayName")
		if name == "" {
			name = id
		}
		result = append(result, member{ID: id, Name: name, Namespace: namespace})
	}
	slices.SortFunc(result, func(a, b member) int { return strings.Compare(a.ID, b.ID) })
	return result, nil
}

func (h ReadRoutes) clusters(w http.ResponseWriter, r *http.Request) {
	result, err := h.members(r.Context())
	if err != nil {
		http.Error(w, "station cluster inventory unavailable", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": result})
}

func (h ReadRoutes) inventory(ctx context.Context, filter string) ([]stationView, error) {
	members, err := h.members(ctx)
	if err != nil {
		return nil, err
	}
	if h.Targets.Members == nil {
		return nil, errors.New("station member registry unavailable")
	}
	result := []stationView{}
	found := filter == ""
	for _, cluster := range members {
		if filter != "" && cluster.ID != filter {
			continue
		}
		found = true
		resource := h.Targets.Management.Resource(enrollmentGVR).Namespace(cluster.Namespace)
		nodes := map[string]corev1.Node{}
		if client, err := h.Targets.Members.MemberClient(ctx, cluster.ID); err == nil && client != nil {
			if list, err := client.CoreV1().Nodes().List(ctx, metav1.ListOptions{}); err == nil && list.GetContinue() == "" {
				for _, node := range list.Items {
					nodes[node.Name] = node
				}
			}
		}
		token := ""
		for {
			records, err := resource.List(ctx, metav1.ListOptions{Limit: 250, Continue: token})
			if err != nil {
				return nil, err
			}
			for i := range records.Items {
				record := &records.Items[i]
				retired, _, err := unstructured.NestedBool(record.Object, "spec", "retired")
				if err != nil || retired || record.GetDeletionTimestamp() != nil || text(record, "spec", "clusterID") != cluster.ID {
					continue
				}
				var view stationView
				view.Metadata.Name, view.Metadata.Namespace, view.Metadata.UID = record.GetName(), cluster.Namespace, string(record.GetUID())
				view.Spec.ClusterID, view.Spec.NodeUID = cluster.ID, text(record, "spec", "nodeUID")
				view.Status.Node.State = "Offline"
				if node, ok := nodes[view.Metadata.Name]; ok && node.DeletionTimestamp == nil {
					switch {
					case string(node.UID) != view.Spec.NodeUID:
						view.Status.Node.State = "Conflict"
					case text(record, "status", "phase") == "Enrolled" &&
						strings.EqualFold(node.Labels["rlark.io/robot-model"], "s1u") &&
						node.Labels[stations.RobotHolderLabel] != stations.RobotHeldVendor &&
						slices.ContainsFunc(node.Status.Conditions, func(c corev1.NodeCondition) bool {
							return c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue
						}):
						view.Status.Node.State = "Bound"
						view.Status.Node.ControlsReady = node.Labels[stationControlReady] == view.Spec.NodeUID
						view.Status.Node.HoldReady = node.Labels[stationHoldReady] == view.Spec.NodeUID
						view.Status.Node.RestartReady = node.Labels[stationRestartReady] == view.Spec.NodeUID
						switch state := node.Labels[stations.RobotPowerStateLabel]; state {
						case "off", "powered", "ready", "estop", "fault":
							view.Status.Node.PowerState = state
						}
					}
				}
				result = append(result, view)
			}
			next := records.GetContinue()
			if next == "" {
				break
			}
			if next == token {
				return nil, errors.New("station inventory cursor did not advance")
			}
			token = next
		}
	}
	if !found {
		return nil, ErrTarget
	}
	slices.SortFunc(result, func(a, b stationView) int { return strings.Compare(stationOrder(a), stationOrder(b)) })
	return result, nil
}

func stationOrder(station stationView) string {
	return station.Spec.ClusterID + "/" + station.Metadata.Name
}

func (h ReadRoutes) stations(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	limit := 100
	if query.Has("limit") {
		var err error
		limit, err = strconv.Atoi(query.Get("limit"))
		if err != nil || limit < 1 || limit > 250 {
			http.Error(w, "invalid station page size", http.StatusBadRequest)
			return
		}
	}
	cursor, err := base64.RawURLEncoding.DecodeString(query.Get("continue"))
	if err != nil || len(cursor) > 512 {
		http.Error(w, "invalid station cursor", http.StatusBadRequest)
		return
	}
	stations, err := h.inventory(r.Context(), query.Get("cluster_id"))
	if err != nil {
		respondLookup(w, err)
		return
	}
	first := 0
	for first < len(stations) && stationOrder(stations[first]) <= string(cursor) {
		first++
	}
	last := min(len(stations), first+limit)
	page := struct {
		Items    []stationView `json:"items"`
		Continue string        `json:"continue,omitempty"`
	}{Items: stations[first:last]}
	if last < len(stations) {
		page.Continue = base64.RawURLEncoding.EncodeToString([]byte(stationOrder(stations[last-1])))
	}
	writeJSON(w, http.StatusOK, page)
}

func (h ReadRoutes) summary(w http.ResponseWriter, r *http.Request) {
	list, err := h.inventory(r.Context(), r.URL.Query().Get("cluster_id"))
	if err != nil {
		respondLookup(w, err)
		return
	}
	states := map[string]int{}
	for _, station := range list {
		states[station.Status.Node.State]++
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": len(list), "byPhase": states})
}

func (h ReadRoutes) node(w http.ResponseWriter, r *http.Request) {
	target, client, err := h.lookup(r)
	if err != nil {
		respondLookup(w, err)
		return
	}
	node, err := client.CoreV1().Nodes().Get(r.Context(), target.Name, metav1.GetOptions{})
	if err != nil || string(node.UID) != target.NodeUID || node.DeletionTimestamp != nil {
		respondLookup(w, ErrTarget)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"name": node.Name, "node_uid": string(node.UID), "cluster_id": target.ClusterID,
		"model": node.Labels["rlark.io/robot-model"], "power_state": node.Labels[stations.RobotPowerStateLabel],
	})
}

func (h ReadRoutes) lookup(r *http.Request) (Target, kubernetes.Interface, error) {
	target := Target{ClusterID: r.URL.Query().Get("cluster_id"), Name: r.PathValue("name"), NodeUID: r.URL.Query().Get("node_uid")}
	namespace := r.URL.Query().Get("namespace")
	if target.ClusterID == "" && namespace != "" {
		members, err := h.members(r.Context())
		if err != nil {
			return Target{}, nil, err
		}
		for _, cluster := range members {
			if cluster.Namespace == namespace {
				target.ClusterID = cluster.ID
				break
			}
		}
	}
	if len(validation.IsDNS1123Subdomain(target.ClusterID)) != 0 ||
		len(validation.IsDNS1123Subdomain(target.NodeUID)) != 0 || len(validation.IsDNS1123Subdomain(target.Name)) != 0 {
		return Target{}, nil, ErrTarget
	}
	owner, err := h.Targets.Resolve(r.Context(), target)
	if err != nil {
		return Target{}, nil, err
	}
	if namespace != "" && owner != namespace {
		return Target{}, nil, ErrTarget
	}
	client, err := h.Targets.Members.MemberClient(r.Context(), target.ClusterID)
	if err != nil {
		return Target{}, nil, err
	}
	if client == nil {
		return Target{}, nil, errors.New("station reader client unavailable")
	}
	return target, client, nil
}

func respondLookup(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrTarget) {
		http.Error(w, "station target unavailable or replaced", http.StatusConflict)
		return
	}
	http.Error(w, "station data unavailable", http.StatusServiceUnavailable)
}

func robotPod(ctx context.Context, client kubernetes.Interface, node string) (string, error) {
	s := stations.RobotAddonNamespace
	addon, err := client.AppsV1().DaemonSets(s).Get(ctx, "s1u-robot", metav1.GetOptions{})
	if err != nil || addon.UID == "" || addon.DeletionTimestamp != nil {
		return "", errors.New("robot add-on identity unavailable")
	}
	pods, err := client.CoreV1().Pods(s).List(ctx, metav1.ListOptions{
		LabelSelector: stations.RobotAddonSelector, FieldSelector: "spec.nodeName=" + node,
	})
	if err != nil || pods.GetContinue() != "" {
		return "", errors.New("robot add-on pods unavailable")
	}
	name := ""
	for i := range pods.Items {
		pod := &pods.Items[i]
		owner := metav1.GetControllerOf(pod)
		if pod.Namespace != s || pod.Spec.NodeName != node || pod.Status.Phase != corev1.PodRunning ||
			pod.DeletionTimestamp != nil || owner == nil || owner.Kind != "DaemonSet" ||
			owner.Name != addon.Name || owner.UID != addon.UID {
			continue
		}
		if name != "" {
			return "", errors.New("robot add-on ownership is ambiguous")
		}
		name = pod.Name
	}
	if name == "" {
		return "", errors.New("robot add-on is unavailable")
	}
	return name, nil
}

func (h ReadRoutes) body(w http.ResponseWriter, r *http.Request) {
	target, stream, err := h.media(r, "/body-state")
	if err != nil {
		respondLookup(w, err)
		return
	}
	defer stream.Close()
	var snapshot struct {
		Version int    `json:"version"`
		NodeUID string `json:"nodeUID"`
	}
	raw, err := io.ReadAll(io.LimitReader(stream, 32<<10))
	if err != nil || json.Unmarshal(raw, &snapshot) != nil || snapshot.Version != 1 || snapshot.NodeUID != target.NodeUID {
		http.Error(w, "body observation does not match this node", http.StatusBadGateway)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": "available", "snapshot": json.RawMessage(raw)})
}

func (h ReadRoutes) camera(w http.ResponseWriter, r *http.Request) {
	view, path, contentType := r.PathValue("view"), "/cameras", "application/json"
	streaming := strings.HasSuffix(r.URL.Path, "/stream")
	if view != "" {
		camera := view
		if !streaming {
			var ok bool
			camera, ok = strings.CutSuffix(camera, ".jpg")
			if !ok {
				http.NotFound(w, r)
				return
			}
		}
		if camera != "wall" && !stations.IsRobotCameraView(camera) {
			http.NotFound(w, r)
			return
		}
		path += "/" + view
		if streaming {
			path += "/stream"
		}
		contentType = "image/jpeg"
	}
	if streaming {
		h.cameraStream(w, r, path)
		return
	}
	_, stream, err := h.media(r, path)
	if err != nil {
		respondLookup(w, err)
		return
	}
	defer stream.Close()
	raw, err := io.ReadAll(io.LimitReader(stream, (8<<20)+1))
	if err != nil || len(raw) > 8<<20 {
		http.Error(w, "camera reply unavailable", http.StatusBadGateway)
		return
	}
	if contentType == "application/json" && !json.Valid(raw) ||
		contentType == "image/jpeg" && (len(raw) < 3 || raw[0] != 0xff || raw[1] != 0xd8 || raw[2] != 0xff) {
		http.Error(w, "unexpected camera response", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", contentType)
	_, _ = w.Write(raw)
}

// Relay only validated JPEG parts from the S1U camera protocol. Bounded
// connections require a fresh session and Node identity check on reconnect.
func (h ReadRoutes) cameraStream(w http.ResponseWriter, r *http.Request, path string) {
	_, stream, err := h.media(r, path)
	if err != nil {
		respondLookup(w, err)
		return
	}
	defer stream.Close()
	if err := relayCameraFrames(w, stream); err != nil {
		http.Error(w, "camera did not provide a JPEG stream", http.StatusBadGateway)
	}
}

func relayCameraFrames(w http.ResponseWriter, stream io.Reader) error {
	const frameLimit = 2 << 20
	reader := multipart.NewReader(io.LimitReader(stream, 64<<20), "s1ucamera")
	writer := multipart.NewWriter(w)
	sent := false
	defer func() {
		if sent {
			_ = writer.Close()
		}
	}()
	for {
		part, err := reader.NextPart()
		if err == nil {
			var frame []byte
			frame, err = io.ReadAll(io.LimitReader(part, frameLimit+1))
			if err == nil && (part.Header.Get("Content-Type") != "image/jpeg" ||
				len(frame) < 3 || len(frame) > frameLimit || frame[0] != 0xff || frame[1] != 0xd8 || frame[2] != 0xff) {
				err = errors.New("invalid camera JPEG frame")
			}
			if err == nil {
				if !sent {
					w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary="+writer.Boundary())
					w.Header().Set("Cache-Control", "no-store")
					w.Header().Set("X-Accel-Buffering", "no")
					sent = true
				}
				headers := textproto.MIMEHeader{"Content-Type": {"image/jpeg"}, "Content-Length": {strconv.Itoa(len(frame))}}
				output, err := writer.CreatePart(headers)
				if err != nil {
					return nil
				}
				if _, err := output.Write(frame); err != nil {
					return nil
				}
				if err := http.NewResponseController(w).Flush(); err != nil {
					return nil
				}
				continue
			}
		}
		if sent {
			return nil
		}
		return err
	}
}

func (h ReadRoutes) media(r *http.Request, path string) (Target, io.ReadCloser, error) {
	timeout := 5 * time.Second
	if strings.HasSuffix(path, "/stream") {
		timeout = 12 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	target, client, err := h.lookup(r.WithContext(ctx))
	if err != nil {
		cancel()
		return Target{}, nil, err
	}
	pod, err := robotPod(ctx, client, target.Name)
	if err != nil {
		cancel()
		return Target{}, nil, err
	}
	// The member credential only needs get on pods/proxy in the designated
	// Addon namespace. The caller cannot supply any part of this proxy path.
	proxy := client.CoreV1().RESTClient()
	if proxy == nil {
		cancel()
		return Target{}, nil, errors.New("member proxy transport unavailable")
	}
	request := proxy.Get().AbsPath("/api/v1/namespaces/" + stations.RobotAddonNamespace + "/pods/" + pod + ":" +
		stations.RobotCameraPort + "/proxy" + path)
	if strings.HasSuffix(path, "/stream") {
		request.Param("fps", "3")
	}
	body, err := request.Stream(ctx)
	if err != nil {
		cancel()
		return Target{}, nil, err
	}
	return target, cancelStream{ReadCloser: body, cancel: cancel}, nil
}

type cancelStream struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (s cancelStream) Close() error {
	defer s.cancel()
	return s.ReadCloser.Close()
}
