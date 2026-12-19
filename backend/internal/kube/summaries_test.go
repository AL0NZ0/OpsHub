package kube

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestPodDisplayStatus(t *testing.T) {
	now := metav1.NewTime(time.Now())
	waiting := func(reason string) corev1.ContainerState {
		return corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason}}
	}
	terminated := func(reason string, code int32) corev1.ContainerState {
		return corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: reason, ExitCode: code}}
	}
	running := corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: now}}

	cases := []struct {
		name string
		pod  *corev1.Pod
		want string
	}{
		{
			name: "Pending 未调度",
			pod:  &corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodPending}},
			want: "Pending",
		},
		{
			name: "ClientFree",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app"}}},
				Status: corev1.PodStatus{Phase: corev1.PodPending, ContainerStatuses: []corev1.ContainerStatus{
					{Name: "app", State: waiting("ContainerCreating")},
				}},
			},
			want: "ContainerCreating",
		},
		{
			name: "PodInitializing 且无 init 容器时保持 Pending",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app"}}},
				Status: corev1.PodStatus{Phase: corev1.PodPending, ContainerStatuses: []corev1.ContainerStatus{
					{Name: "app", State: waiting("PodInitializing")},
				}},
			},
			want: "Pending",
		},
		{
			name: "Init 容器运行中 Init:0/2",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{InitContainers: []corev1.Container{{Name: "init-a"}, {Name: "init-b"}}, Containers: []corev1.Container{{Name: "app"}}},
				Status: corev1.PodStatus{Phase: corev1.PodPending, InitContainerStatuses: []corev1.ContainerStatus{
					{Name: "init-a", State: running},
				}},
			},
			want: "Init:0/2",
		},
		{
			name: "Init 容器镜像拉取失败 Init:ErrImagePull",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{InitContainers: []corev1.Container{{Name: "init-a"}}, Containers: []corev1.Container{{Name: "app"}}},
				Status: corev1.PodStatus{Phase: corev1.PodPending, InitContainerStatuses: []corev1.ContainerStatus{
					{Name: "init-a", State: waiting("ErrImagePull")},
				}},
			},
			want: "Init:ErrImagePull",
		},
		{
			name: "Init 容器首个已完成第二个初始化中",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{InitContainers: []corev1.Container{{Name: "init-a"}, {Name: "init-b"}}, Containers: []corev1.Container{{Name: "app"}}},
				Status: corev1.PodStatus{Phase: corev1.PodPending, InitContainerStatuses: []corev1.ContainerStatus{
					{Name: "init-a", State: terminated("Completed", 0)},
					{Name: "init-b", State: running},
				}},
			},
			want: "Init:1/2",
		},
		{
			name: "业务容器 ErrImagePull / InvalidImageName",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app"}}},
				Status: corev1.PodStatus{Phase: corev1.PodPending, ContainerStatuses: []corev1.ContainerStatus{
					{Name: "app", State: waiting("InvalidImageName")},
				}},
			},
			want: "InvalidImageName",
		},
		{
			name: "Running 但容器 CrashLoopBackOff",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app"}}},
				Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{
					{Name: "app", State: waiting("CrashLoopBackOff")},
				}},
			},
			want: "CrashLoopBackOff",
		},
		{
			name: "多容器取第一个容器的等待原因",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "a"}, {Name: "b"}}},
				Status: corev1.PodStatus{Phase: corev1.PodPending, ContainerStatuses: []corev1.ContainerStatus{
					{Name: "a", State: waiting("ContainerCreating")},
					{Name: "b", State: waiting("ImagePullBackOff")},
				}},
			},
			want: "ContainerCreating",
		},
		{
			name: "正常 Running",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app"}}},
				Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{
					{Name: "app", State: running},
				}},
			},
			want: "Running",
		},
		{
			name: "删除中 Terminating 优先",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{DeletionTimestamp: &now},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app"}}},
				Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{
					{Name: "app", State: running},
				}},
			},
			want: "Terminating",
		},
		{
			name: "Succeeded 显示 Completed（对齐 kubectl）",
			pod:  &corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodSucceeded}},
			want: "Completed",
		},
		{
			name: "Failed 无原因显示 Error（对齐 kubectl）",
			pod:  &corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodFailed}},
			want: "Error",
		},
		{
			name: "Failed 带 Evicted",
			pod:  &corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Evicted"}},
			want: "Evicted",
		},
		{
			name: "Terminated OOMKilled",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app"}}},
				Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{
					{Name: "app", State: terminated("OOMKilled", 137)},
				}},
			},
			want: "OOMKilled",
		},
	}
	for _, tc := range cases {
		if got := podDisplayStatus(tc.pod); got != tc.want {
			t.Errorf("%s: podDisplayStatus = %q, want %q", tc.name, got, tc.want)
		}
	}

	// podRow 必须同时带 status、phase、reason，且 ready 统计不受影响
	row := podRow(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app"}}},
		Status: corev1.PodStatus{Phase: corev1.PodPending, ContainerStatuses: []corev1.ContainerStatus{
			{Name: "app", State: waiting("ContainerCreating")},
		}},
	})
	if row["status"] != "ContainerCreating" || row["phase"] != "Pending" || row["ready"] != "0/1" {
		t.Fatalf("podRow unexpected: status=%v phase=%v ready=%v", row["status"], row["phase"], row["ready"])
	}
}

func TestPodImageDetails(t *testing.T) {
	appImage := "registry.example.com/team/app:1.2.3"
	initImage := "registry.example.com/team/init:0.9"
	pod := corev1.Pod{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "test"},
		Spec: corev1.PodSpec{
			InitContainers: []corev1.Container{{Name: "init", Image: initImage}},
			Containers: []corev1.Container{{
				Name:  "app",
				Image: appImage,
				Env: []corev1.EnvVar{
					{Name: "MODE", Value: "prod"},
					{Name: "DB_PASSWORD", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: "db-secret"},
						Key:                  "password",
					}}},
				},
				EnvFrom: []corev1.EnvFromSource{{
					Prefix:       "CM_",
					ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "app-config"}},
				}},
			}},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodPending,
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "app", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}}},
			},
			InitContainerStatuses: []corev1.ContainerStatus{
				{Name: "init", Image: initImage, ImageID: "sha256:initid", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Completed", ExitCode: 0}}},
			},
		},
	}
	raw, err := json.Marshal(pod)
	if err != nil {
		t.Fatal(err)
	}
	c := mockCluster(t, func(r *http.Request) (*http.Response, error) {
		body := `{"items":[]}`
		if r.URL.Path == "/api/v1/namespaces/test/pods/demo" {
			body = string(raw)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})

	row := podRow(&pod)
	if imgs, ok := row["images"].([]string); !ok || len(imgs) != 1 || imgs[0] != appImage {
		t.Fatalf("row images = %#v", row["images"])
	}
	if imgs, ok := row["initImages"].([]string); !ok || len(imgs) != 1 || imgs[0] != initImage {
		t.Fatalf("row initImages = %#v", row["initImages"])
	}

	detail, err := PodDetail(t.Context(), c, "test", "demo")
	if err != nil {
		t.Fatal(err)
	}
	images, ok := detail["images"].([]string)
	if !ok || len(images) != 2 || images[0] != initImage || images[1] != appImage {
		t.Fatalf("detail images = %#v", detail["images"])
	}
	if inits, ok := detail["initContainers"].([]map[string]any); !ok || len(inits) != 1 || inits[0]["image"] != initImage {
		t.Fatalf("detail initContainers = %#v", detail["initContainers"])
	}
	statuses := detail["containerStatuses"].([]map[string]any)
	if len(statuses) != 1 || statuses[0]["image"] != appImage {
		t.Fatalf("container statuses should fall back to spec image: %#v", statuses)
	}
	initStatuses := detail["initContainerStatuses"].([]map[string]any)
	if len(initStatuses) != 1 || initStatuses[0]["imageID"] != "sha256:initid" || initStatuses[0]["image"] != initImage {
		t.Fatalf("init statuses = %#v", initStatuses)
	}
	if initStatuses[0]["state"] != "terminated" || initStatuses[0]["reason"] != "Completed" || initStatuses[0]["exitCode"] != 0 || initStatuses[0]["ready"] != false {
		t.Fatalf("init status structured fields = %#v", initStatuses[0])
	}
	app := detail["containers"].([]map[string]any)[0]
	env := app["env"].([]map[string]any)
	if len(env) != 2 || env[0]["name"] != "MODE" || env[0]["value"] != "prod" || env[0]["source"] != nil {
		t.Fatalf("literal env = %#v", env[0])
	}
	if env[1]["name"] != "DB_PASSWORD" || env[1]["value"] != "" || env[1]["source"] != "secretKeyRef" || env[1]["ref"] != "db-secret/password" {
		t.Fatalf("valueFrom env = %#v", env[1])
	}
	envFrom := app["envFrom"].([]map[string]any)
	if len(envFrom) != 1 || envFrom[0]["prefix"] != "CM_" || envFrom[0]["source"] != "configMapRef" || envFrom[0]["ref"] != "app-config" {
		t.Fatalf("envFrom = %#v", envFrom)
	}
}
