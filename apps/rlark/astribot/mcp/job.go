package mcp

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

const (
	// WorkloadLabelKey and WorkloadLabelAgentSim identify Jobs owned by AgentSim.
	// astriguard_stop_agentsim_job refuses to suspend any Job missing this label.
	WorkloadLabelKey      = "rlark.io/workload"
	WorkloadLabelAgentSim = "agentsim"

	// Mode and metadata labels attached to AgentSim Jobs.
	ModeLabelKey       = "rlark.io/agentsim-mode"
	SessionLabelKey    = "rlark.io/agentsim-session"
	RobotTypeLabelKey  = "rlark.io/robot-type"
	SDKVersionLabelKey = "rlark.io/sdk-version"

	// Robot labels and annotations defined by RLark station controllers.
	RobotModelLabel       = "rlark.io/robot-model"
	RobotPlaceLabel       = "rlark.io/place"
	RobotPlaceSetLabel    = "rlark.io/robot-place"
	RobotHolderLabel      = "rlark.io/robot-holder"
	RobotPowerStateLabel  = "rlark.io/power-state"
	RobotClaimLabel       = "rlark.io/robot-claim"
	CalibratedLabel       = "rlark.io/calibrated"
	CalibrationAnnotation = "rlark.io/robot-calibration"
	RobotNameAnnotation   = "rlark.io/robot-name"
	RobotNSAnnotation     = "rlark.io/robot-namespace"

	// Mode values for AgentSim Jobs.
	ModeInteractive = "interactive"
	ModeEpisodePool = "episode_pool"

	// Default runtime image, storage, and service ports.
	DefaultAgentSimImage     = "registry.rlark.internal:5443/rlark/agentsim:dev"
	DefaultAgentSimDomain    = "agentsim"
	DefaultKPFSStorageName   = "kpfs"
	StorageRefDriver         = "storage.rlark.io"
	KPFSSubpathBase          = "post_train/agent_sim"
	FleetRunnerKPFSSubpath   = "post_train/fleet/runner"
	DefaultInteractivePort   = 8742
	DefaultAgentSimMCPPort   = 8762
	DefaultEpisodeServerPort = 8790

	maxGPUs     = 64
	maxReplicas = 64
)

var (
	sessionIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)
	jobNamePattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
)

// SubmitJobRequest defines validated inputs for astriguard_submit_agentsim_job.
type SubmitJobRequest struct {
	Mode           string `json:"mode"`
	RobotType      string `json:"robot_type"`
	SDKVersion     string `json:"sdk_version"`
	SessionID      string `json:"session_id"`
	GPUs           int    `json:"gpus,omitempty"`
	Replicas       int    `json:"replicas,omitempty"`
	Image          string `json:"image,omitempty"`
	JobName        string `json:"job_name,omitempty"`
	Domain         string `json:"domain,omitempty"`
	ClusterID      string `json:"cluster_id,omitempty"`
	RobotName      string `json:"robot_name,omitempty"`
	RobotNamespace string `json:"robot_namespace,omitempty"`
	DryRun         bool   `json:"dry_run,omitempty"`
}

// CalibrationInfo captures active camera calibration metadata read from a robot Node.
type CalibrationInfo struct {
	RobotName      string `json:"robot_name"`
	RobotNamespace string `json:"robot_namespace"`
	Calibrated     string `json:"calibrated,omitempty"`
	Calibration    string `json:"calibration,omitempty"`
	Present        bool   `json:"present"`
}

func normalizeAndValidateSubmit(req SubmitJobRequest) (SubmitJobRequest, error) {
	req.Mode = strings.TrimSpace(req.Mode)
	req.RobotType = strings.TrimSpace(req.RobotType)
	req.SDKVersion = strings.TrimSpace(req.SDKVersion)
	req.SessionID = strings.TrimSpace(req.SessionID)
	req.Image = cmp.Or(strings.TrimSpace(req.Image), DefaultAgentSimImage)
	req.Domain = cmp.Or(strings.TrimSpace(req.Domain), DefaultAgentSimDomain)
	req.ClusterID = strings.TrimSpace(req.ClusterID)
	req.RobotName = strings.TrimSpace(req.RobotName)
	req.RobotNamespace = strings.TrimSpace(req.RobotNamespace)
	req.JobName = strings.TrimSpace(req.JobName)

	switch req.Mode {
	case ModeInteractive, ModeEpisodePool:
	default:
		return req, fmt.Errorf("invalid mode %q: must be %q or %q", req.Mode, ModeInteractive, ModeEpisodePool)
	}
	if err := validateAssetSegment("robot_type", req.RobotType); err != nil {
		return req, err
	}
	if err := validateAssetSegment("sdk_version", req.SDKVersion); err != nil {
		return req, err
	}
	if !sessionIDPattern.MatchString(req.SessionID) {
		return req, fmt.Errorf("invalid session_id %q: must match %s", req.SessionID, sessionIDPattern.String())
	}
	if req.GPUs == 0 {
		req.GPUs = 1
	}
	if req.GPUs < 1 || req.GPUs > maxGPUs {
		return req, fmt.Errorf("invalid gpus %d: must be between 1 and %d", req.GPUs, maxGPUs)
	}
	if req.Mode == ModeInteractive && req.GPUs != 1 {
		return req, fmt.Errorf("interactive mode requires exactly 1 GPU (got %d)", req.GPUs)
	}
	if req.Replicas == 0 {
		req.Replicas = 1
	}
	if req.Replicas < 1 || req.Replicas > maxReplicas {
		return req, fmt.Errorf("invalid replicas %d: must be between 1 and %d", req.Replicas, maxReplicas)
	}
	if strings.ContainsAny(req.Image, " \t\r\n") {
		return req, fmt.Errorf("invalid image %q: must not contain whitespace", req.Image)
	}
	if req.JobName == "" {
		req.JobName = "agentsim-" + req.SessionID
	}
	if !jobNamePattern.MatchString(req.JobName) || strings.HasSuffix(req.JobName, "-") {
		return req, fmt.Errorf("invalid job_name %q: must be a lowercase DNS label (max 63 chars)", req.JobName)
	}
	if req.RobotNamespace != "" && req.RobotName == "" {
		return req, errors.New("robot_name is required when robot_namespace is specified")
	}
	if req.RobotNamespace != "" {
		if err := validatePathToken("robot_namespace", req.RobotNamespace); err != nil {
			return req, err
		}
	}
	if req.RobotName != "" {
		if err := validatePathToken("robot_name", req.RobotName); err != nil {
			return req, err
		}
	}
	return req, nil
}

// BuildAgentSimJob builds a canonical RLark Job CR for AgentSim with the
// required ownership label, KPFS subpaths via storage.rlark.io, and optional
// calibration metadata injected from a physical robot Node.
func BuildAgentSimJob(req SubmitJobRequest, cal *CalibrationInfo) (*rlarkv1alpha1.Job, error) {
	req, err := normalizeAndValidateSubmit(req)
	if err != nil {
		return nil, err
	}

	var runInline string
	var ports []corev1.ContainerPort
	taskName := "agentsim"
	if req.Mode == ModeInteractive {
		runInline = fmt.Sprintf("exec agentsim all --port %d --mcp-port %d", DefaultInteractivePort, DefaultAgentSimMCPPort)
		ports = []corev1.ContainerPort{
			{Name: "workbench", ContainerPort: DefaultInteractivePort},
			{Name: "mcp", ContainerPort: DefaultAgentSimMCPPort},
		}
	} else {
		taskName = "episode-server"
		runInline = fmt.Sprintf("exec agentsim episode-server --port %d", DefaultEpisodeServerPort)
		ports = []corev1.ContainerPort{
			{Name: "episode-server", ContainerPort: DefaultEpisodeServerPort},
		}
	}

	env := []corev1.EnvVar{
		{Name: "AGENTSIM_MODE", Value: req.Mode},
		{Name: "AGENTSIM_SESSION_ID", Value: req.SessionID},
		{Name: "AGENTSIM_ROBOT_TYPE", Value: req.RobotType},
		{Name: "AGENTSIM_SDK_VERSION", Value: req.SDKVersion},
		{Name: "AGENTSIM_ROBOT_DIR", Value: "/robot"},
		{Name: "AGENTSIM_ASSETS_DIR", Value: "/assets"},
		{Name: "AGENTSIM_CACHE_DIR", Value: "/cache"},
		{Name: "AGENTSIM_WORKSPACE_DIR", Value: "/workspace"},
		{Name: "FLEET_RUNNER_DIR", Value: "/fleet/runner"},
	}

	annotations := map[string]string{}
	if cal != nil {
		annotations[RobotNameAnnotation] = cal.RobotName
		annotations[RobotNSAnnotation] = cal.RobotNamespace
		env = append(env,
			corev1.EnvVar{Name: "AGENTSIM_ROBOT_NAME", Value: cal.RobotName},
			corev1.EnvVar{Name: "AGENTSIM_ROBOT_NAMESPACE", Value: cal.RobotNamespace},
		)
		if cal.Calibrated != "" {
			annotations[CalibratedLabel] = cal.Calibrated
			env = append(env, corev1.EnvVar{Name: "AGENTSIM_CALIBRATED", Value: cal.Calibrated})
		}
		if cal.Calibration != "" {
			annotations[CalibrationAnnotation] = cal.Calibration
			env = append(env, corev1.EnvVar{Name: "AGENTSIM_ROBOT_CALIBRATION", Value: cal.Calibration})
		}
	}
	if len(annotations) == 0 {
		annotations = nil
	}

	gpuQty := resource.MustParse(fmt.Sprintf("%d", req.GPUs))
	workloadParams, err := json.Marshal(map[string]any{
		"run": map[string]any{"inline": runInline},
	})
	if err != nil {
		return nil, fmt.Errorf("encode workload parameters: %w", err)
	}
	carrierParams, err := json.Marshal(map[string]any{
		"replicas": req.Replicas,
	})
	if err != nil {
		return nil, fmt.Errorf("encode carrier parameters: %w", err)
	}

	var nodeSelector map[string]string
	if req.ClusterID != "" {
		nodeSelector = map[string]string{rlarkv1alpha1.LabelClusterID: req.ClusterID}
	}

	job := &rlarkv1alpha1.Job{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "rlinf.io/v1alpha1",
			Kind:       "Job",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name: req.JobName,
			Labels: map[string]string{
				WorkloadLabelKey:   WorkloadLabelAgentSim,
				ModeLabelKey:       req.Mode,
				SessionLabelKey:    req.SessionID,
				RobotTypeLabelKey:  req.RobotType,
				SDKVersionLabelKey: req.SDKVersion,
			},
			Annotations: annotations,
		},
		Spec: rlarkv1alpha1.JobSpec{
			Domain: req.Domain,
			Tasks: []rlarkv1alpha1.JobTaskTemplate{
				{
					Name: taskName,
					Head: true,
					TaskSpec: rlarkv1alpha1.TaskSpec{
						Role:      "Actor",
						Placement: rlarkv1alpha1.TaskPlacementSpec{NodeSelector: nodeSelector},
						Runtime:   rlarkv1alpha1.TaskRuntimeSpec{Kind: "Kubernetes"},
						Workload: rlarkv1alpha1.TaskWorkloadSpec{
							Kind:       "rlinf.io/ray",
							Version:    "v1",
							Parameters: apiextensionsv1.JSON{Raw: workloadParams},
							Carrier: rlarkv1alpha1.TaskWorkloadCarrier{
								Type:       "rlinf.io/kubernetes-deployment",
								Version:    "v1",
								Parameters: apiextensionsv1.JSON{Raw: carrierParams},
							},
							Template: &corev1.PodTemplateSpec{
								Spec: corev1.PodSpec{
									RestartPolicy: corev1.RestartPolicyAlways,
									Containers: []corev1.Container{
										{
											Name:            "main",
											Image:           req.Image,
											ImagePullPolicy: corev1.PullIfNotPresent,
											Env:             env,
											Ports:           ports,
											Resources: corev1.ResourceRequirements{
												Requests: corev1.ResourceList{"nvidia.com/gpu": gpuQty},
												Limits:   corev1.ResourceList{"nvidia.com/gpu": gpuQty},
											},
											VolumeMounts: []corev1.VolumeMount{
												{
													Name:      "kpfs-ro",
													MountPath: "/robot",
													SubPath:   fmt.Sprintf("%s/robots/%s/%s", KPFSSubpathBase, req.RobotType, req.SDKVersion),
													ReadOnly:  true,
												},
												{
													Name:      "kpfs-ro",
													MountPath: "/assets",
													SubPath:   KPFSSubpathBase + "/assets",
													ReadOnly:  true,
												},
												{
													Name:      "kpfs-ro",
													MountPath: "/fleet/runner",
													SubPath:   FleetRunnerKPFSSubpath,
													ReadOnly:  true,
												},
												{
													Name:      "kpfs-rw",
													MountPath: "/cache",
													SubPath:   KPFSSubpathBase + "/cache/isaac",
												},
												{
													Name:      "kpfs-rw",
													MountPath: "/workspace",
													SubPath:   fmt.Sprintf("%s/sessions/%s", KPFSSubpathBase, req.SessionID),
												},
											},
										},
									},
									Volumes: []corev1.Volume{
										{
											Name: "kpfs-ro",
											VolumeSource: corev1.VolumeSource{
												CSI: &corev1.CSIVolumeSource{
													Driver:           StorageRefDriver,
													ReadOnly:         boolPtr(true),
													VolumeAttributes: map[string]string{"storage": DefaultKPFSStorageName},
												},
											},
										},
										{
											Name: "kpfs-rw",
											VolumeSource: corev1.VolumeSource{
												CSI: &corev1.CSIVolumeSource{
													Driver:           StorageRefDriver,
													VolumeAttributes: map[string]string{"storage": DefaultKPFSStorageName},
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}
	return job, nil
}

func isAgentSimJob(job *rlarkv1alpha1.Job) bool {
	return job != nil && job.Labels[WorkloadLabelKey] == WorkloadLabelAgentSim
}

func jobEndpoints(job *rlarkv1alpha1.Job) map[string]any {
	endpoints := map[string]any{
		"job_api": jobsAPIPath + "/" + job.Name,
	}
	mode := job.Labels[ModeLabelKey]
	if mode != "" {
		endpoints["mode"] = mode
	}
	ports := map[string]int32{}
	for _, task := range job.Spec.Tasks {
		if task.Workload.Template == nil {
			continue
		}
		for _, c := range task.Workload.Template.Spec.Containers {
			for _, p := range c.Ports {
				if p.Name != "" {
					ports[p.Name] = p.ContainerPort
				}
			}
		}
	}
	if len(ports) > 0 {
		endpoints["ports"] = ports
	}
	return endpoints
}

func extractCalibration(node *rlarkv1alpha1.Node) *CalibrationInfo {
	if node == nil {
		return nil
	}
	calibrated := node.Labels[CalibratedLabel]
	calibration := node.Annotations[CalibrationAnnotation]
	return &CalibrationInfo{
		RobotName:      node.Name,
		RobotNamespace: node.Namespace,
		Calibrated:     calibrated,
		Calibration:    calibration,
		Present:        calibrated != "" || calibration != "",
	}
}

func boolPtr(v bool) *bool { return &v }
