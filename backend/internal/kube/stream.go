package kube

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"

	"github.com/gorilla/websocket"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"
)

type LogOptions struct {
	Container  string
	Tail       int64
	Follow     bool
	Previous   bool
	Timestamps bool
}

func PodLogs(ctx context.Context, c *Client, ns, name string, opts LogOptions) (io.ReadCloser, error) {
	if opts.Container == "" {
		pod, err := c.Typed.CoreV1().Pods(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		var pick string
		if len(pod.Spec.Containers) > 0 {
			pick = pod.Spec.Containers[0].Name
		}
		opts.Container = pick
	}
	if opts.Tail <= 0 || opts.Tail > 10000 {
		opts.Tail = 500
	}
	req := c.Typed.CoreV1().Pods(ns).GetLogs(name, &corev1.PodLogOptions{
		Container:  opts.Container,
		TailLines:  &opts.Tail,
		Follow:     opts.Follow,
		Previous:   opts.Previous,
		Timestamps: opts.Timestamps,
	})
	return req.Stream(ctx)
}

// WSMessage 是终端 WebSocket 的 JSON 帧。
type WSMessage struct {
	Type string `json:"type"` // input | resize | stdout | exit | error
	Data string `json:"data,omitempty"`
	Cols uint16 `json:"cols,omitempty"`
	Rows uint16 `json:"rows,omitempty"`
}

type sizeQueue struct {
	ch chan remotecommand.TerminalSize
}

func (q *sizeQueue) Next() *remotecommand.TerminalSize {
	s, ok := <-q.ch
	if !ok {
		return nil
	}
	return &s
}

// ServeExec 把 WebSocket 与 K8s SPDY exec 流桥接，阻塞直到连接或进程结束。
func ServeExec(ctx context.Context, conn *websocket.Conn, c *Client, ns, pod, container, shell string) {
	defer conn.Close()
	if shell == "" {
		shell = "/bin/sh"
	}
	if container == "" {
		p, err := c.Typed.CoreV1().Pods(ns).Get(ctx, pod, metav1.GetOptions{})
		if err != nil {
			_ = conn.WriteJSON(WSMessage{Type: "error", Data: err.Error()})
			return
		}
		if len(p.Spec.Containers) > 0 {
			container = p.Spec.Containers[0].Name
		}
	}
	req := c.Typed.CoreV1().RESTClient().Post().
		Resource("pods").Name(pod).Namespace(ns).SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Container: container,
			Command:   []string{shell},
			Stdin:     true,
			Stdout:    true,
			Stderr:    false,
			TTY:       true,
		}, scheme.ParameterCodec)
	exec, err := remotecommand.NewSPDYExecutor(c.Config, "POST", req.URL())
	if err != nil {
		_ = conn.WriteJSON(WSMessage{Type: "error", Data: err.Error()})
		return
	}

	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()
	sizes := &sizeQueue{ch: make(chan remotecommand.TerminalSize, 8)}

	var writeMu sync.Mutex
	send := func(m WSMessage) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return conn.WriteJSON(m)
	}

	// 客户端 -> 容器
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				_ = stdinW.Close()
				close(sizes.ch)
				return
			}
			var m WSMessage
			if err := json.Unmarshal(data, &m); err != nil {
				continue
			}
			switch m.Type {
			case "input":
				_, _ = stdinW.Write([]byte(m.Data))
			case "resize":
				select {
				case sizes.ch <- remotecommand.TerminalSize{Width: m.Cols, Height: m.Rows}:
				default:
				}
			}
		}
	}()

	// 容器 stdout -> 客户端
	outDone := make(chan struct{})
	go func() {
		defer close(outDone)
		buf := make([]byte, 4096)
		for {
			n, err := stdoutR.Read(buf)
			if n > 0 {
				if werr := send(WSMessage{Type: "stdout", Data: string(buf[:n])}); werr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()

	streamErr := exec.StreamWithContext(ctx, remotecommand.StreamOptions{
		Stdin:             stdinR,
		Stdout:            stdoutW,
		Stderr:            nil,
		Tty:               true,
		TerminalSizeQueue: sizes,
	})
	_ = stdoutW.Close()
	_ = stdinW.Close()
	<-outDone
	if streamErr != nil && !errors.Is(streamErr, context.Canceled) && !errors.Is(streamErr, io.EOF) {
		_ = send(WSMessage{Type: "error", Data: streamErr.Error()})
		return
	}
	_ = send(WSMessage{Type: "exit"})
}
