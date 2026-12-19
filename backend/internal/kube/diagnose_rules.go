package kube

import (
	"fmt"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var nodeProblems = map[corev1.NodeConditionType][2]string{
	corev1.NodeDiskPressure:       {"节点磁盘压力", "检查 nodefs、imagefs 的空间和 inode 使用量，核对 kubelet 驱逐事件。"},
	corev1.NodeMemoryPressure:     {"节点内存压力", "检查节点可用内存和 Pod 实际内存用量，关联驱逐与 OOM 记录。"},
	corev1.NodePIDPressure:        {"节点进程数压力", "检查 PID 使用量、进程上限和异常增长的容器。"},
	corev1.NodeNetworkUnavailable: {"节点网络不可用", "检查该节点的 CNI Pod、网络插件日志和路由。"},
}

func inspectNode(s *diagScan, n *corev1.Node) {
	ready := "Ready 条件缺失"
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady {
			ready = "Ready=" + string(c.Status) + suffixReason(c.Reason)
		}
		if problem, ok := nodeProblems[c.Type]; ok && c.Status == corev1.ConditionTrue {
			s.add(n, "Node", "warning", problem[0], string(c.Type)+"=True"+suffixReason(c.Reason), problem[1])
		}
	}
	if !nodeReady(n) {
		s.add(n, "Node", "critical", "节点未就绪（NotReady）", ready, "核对最近的心跳与节点事件，检查 kubelet、容器运行时和节点网络。")
	} else if n.Spec.Unschedulable {
		s.add(n, "Node", "info", "节点已禁止调度", "spec.unschedulable=true", "核对维护计划，确认是否仍需禁止调度。")
	}
}

func inspectPod(s *diagScan, p *corev1.Pod, now time.Time) {
	report := func(level, title, evidence, tip string) *DiagIssue {
		it := s.add(p, "Pod", level, title, evidence, tip)
		it.Node = p.Spec.NodeName
		return it
	}
	if p.DeletionTimestamp != nil {
		if now.Sub(p.DeletionTimestamp.Time) > 10*time.Minute {
			report("warning", "Pod 删除超时", "已超过删除期限 10 分钟", "检查节点连通性、卷卸载、preStop 和 finalizers。")
		}
		return
	}
	if p.Status.Phase == corev1.PodSucceeded {
		return
	}
	before := len(s.items)
	var restarts int64
	for _, statuses := range [][]corev1.ContainerStatus{p.Status.InitContainerStatuses, p.Status.ContainerStatuses} {
		for _, cs := range statuses {
			restarts += int64(cs.RestartCount)
			term := cs.State.Terminated
			if term == nil {
				term = cs.LastTerminationState.Terminated
			}
			evidence := fmt.Sprintf("容器 %s · 重启 %d 次", cs.Name, cs.RestartCount)
			if term != nil {
				exit := "当前退出"
				if cs.State.Terminated == nil {
					exit = "上次退出"
				}
				evidence += fmt.Sprintf(" · %s exitCode=%d", exit, term.ExitCode) + suffixReason(term.Reason)
			}
			var title, tip string
			level := "warning"
			if w := cs.State.Waiting; w != nil {
				switch w.Reason {
				case "CrashLoopBackOff":
					title = "反复崩溃重启"
					level = "critical"
					tip = "查看上次容器日志和退出码，检查启动配置、依赖及存活探针。"
				case "ImagePullBackOff", "ErrImagePull", "InvalidImageName", "ErrImageNeverPull":
					title = "镜像拉取失败"
					tip = "核对镜像仓库、标签和 imagePullSecrets，并检查节点到仓库的网络。"
				case "CreateContainerConfigError", "CreateContainerError", "RunContainerError":
					title = "容器创建失败"
					tip = "检查引用的 ConfigMap、Secret、卷挂载和安全上下文。"
				}
				if title != "" {
					title += " · " + w.Reason
				}
			}
			if term != nil && term.Reason == "OOMKilled" &&
				(cs.State.Terminated != nil || !term.FinishedAt.Time.Before(now.Add(-time.Hour))) {
				if title == "" {
					title = "容器内存溢出 · OOMKilled"
				}
				if level == "critical" || tip == "" {
					tip = "核对容器内存峰值与 limits.memory，结合节点内存压力和上次日志排查。"
				}
			}
			if title != "" {
				report(level, title, evidence, tip).Container = cs.Name
			}
		}
	}
	if len(s.items) != before {
		return
	}
	switch p.Status.Phase {
	case corev1.PodPending:
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse && c.Reason == corev1.PodReasonUnschedulable {
				report("warning", "Pod 无法调度 · Unschedulable", "PodScheduled=False · "+c.Reason, "查看 FailedScheduling 事件，核对资源 requests、污点容忍、亲和性和 PVC 绑定。")
				return
			}
		}
		if p.CreationTimestamp.IsZero() || now.Sub(p.CreationTimestamp.Time) >= 5*time.Minute {
			report("warning", "Pod 等待启动", "phase=Pending"+suffixReason(p.Status.Reason), "查看调度、挂载和镜像拉取事件，检查初始化容器状态。")
		}
	case corev1.PodFailed, corev1.PodUnknown:
		report("warning", "Pod 状态异常"+suffixReason(p.Status.Reason), "phase="+string(p.Status.Phase)+suffixReason(p.Status.Reason), "查看 Pod 退出原因和事件，检查节点状态和所属工作负载。")
	case corev1.PodRunning:
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodReady && c.Status != corev1.ConditionTrue && !c.LastTransitionTime.IsZero() && now.Sub(c.LastTransitionTime.Time) >= 5*time.Minute {
				report("warning", "Pod 持续未就绪", "Ready="+string(c.Status)+" ≥ 5 分钟"+suffixReason(c.Reason), "检查 readinessProbe、就绪门和依赖服务，查看容器日志。")
				return
			}
		}
		if restarts >= 5 {
			report("info", fmt.Sprintf("累计重启 %d 次", restarts), "restartCount 合计 ≥ 5，包含初始化容器", "累计值不代表近期频率。结合最近退出时间判断是否仍在重启。")
		}
	}
}

func inspectDeployment(s *diagScan, d *appsv1.Deployment) {
	if d.DeletionTimestamp != nil {
		return
	}
	for _, c := range d.Status.Conditions {
		if !d.Spec.Paused && d.Status.ObservedGeneration >= d.Generation && c.Type == appsv1.DeploymentProgressing && c.Status == corev1.ConditionFalse && c.Reason == "ProgressDeadlineExceeded" {
			s.add(d, "Workload", "critical", "Deployment 发布超时", "Progressing=False · "+c.Reason, "检查新 ReplicaSet 和对应 Pod 的启动事件、镜像拉取及就绪探针。")
			return
		}
	}
	inspectReplicas(s, d, d.Spec.Replicas, d.Status.ReadyReplicas, "检查关联 Pod、ReplicaSet 和发布事件，确认调度与就绪探针状态。")
}

func inspectReplicas(s *diagScan, obj metav1.Object, replicas *int32, ready int32, tip string) {
	desired := int32(1)
	if replicas != nil {
		desired = *replicas
	}
	if ready < desired {
		s.add(obj, "Workload", "warning", "副本未就绪", fmt.Sprintf("readyReplicas=%d · 期望 %d", ready, desired), tip)
	}
}

func inspectStatefulSet(s *diagScan, d *appsv1.StatefulSet) {
	if d.DeletionTimestamp == nil {
		inspectReplicas(s, d, d.Spec.Replicas, d.Status.ReadyReplicas, "检查有状态副本的 PVC 绑定、启动顺序和调度约束。")
	}
}

func inspectDaemonSet(s *diagScan, d *appsv1.DaemonSet) {
	if d.DeletionTimestamp != nil {
		return
	}
	if d.Status.NumberReady < d.Status.DesiredNumberScheduled {
		s.add(d, "Workload", "warning", "DaemonSet 节点覆盖不足", fmt.Sprintf("numberReady=%d · 期望 %d", d.Status.NumberReady, d.Status.DesiredNumberScheduled), "检查目标节点状态、污点容忍和守护进程 Pod 的启动事件。")
	}
}

func inspectJob(s *diagScan, j *batchv1.Job) {
	if j.DeletionTimestamp != nil {
		return
	}
	for _, c := range j.Status.Conditions {
		if c.Type == batchv1.JobFailed && c.Status == corev1.ConditionTrue {
			s.add(j, "Workload", "warning", "Job 执行失败", "Failed=True"+suffixReason(c.Reason), "检查任务 Pod 的退出码和日志，核对重试次数及 activeDeadlineSeconds。")
			return
		}
	}
}

func inspectClaim(s *diagScan, p *corev1.PersistentVolumeClaim) {
	if p.DeletionTimestamp != nil {
		return
	}
	switch p.Status.Phase {
	case corev1.ClaimLost:
		s.add(p, "Storage", "critical", "PVC 已丢失绑定卷", "phase=Lost", "核对原 PV 和存储后端状态，确认数据可用性。")
	case corev1.ClaimPending:
		s.add(p, "Storage", "warning", "PVC 未绑定", "phase=Pending", "先确认 StorageClass 是否使用 WaitForFirstConsumer，再检查使用它的 Pod 调度与动态制备事件。")
	}
}

func inspectVolume(s *diagScan, p *corev1.PersistentVolume) {
	if p.DeletionTimestamp == nil && p.Status.Phase == corev1.VolumeFailed {
		s.add(p, "Storage", "critical", "PV 处理失败", "phase=Failed"+suffixReason(p.Status.Reason), "核对回收策略和后端卷状态，查看存储控制器事件。")
	}
}
