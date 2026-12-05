// Package unitycli talks to the real Unity CLI (`unity`).
package unitycli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/czy-moyu/upool/internal/home"
)

// InShimEnv is set on every process upool starts, so a shim that finds itself
// running inside another shim call passes straight through.
const InShimEnv = "UPOOL_IN_SHIM"

// Client runs the real unity binary.
type Client struct {
	Path string
}

// Resolve finds the real unity CLI: an explicit path, else the first `unity`
// on PATH that is not upool's own shim, else the default install location.
func Resolve(explicit string) (string, error) {
	if explicit != "" {
		if fileExists(explicit) {
			return explicit, nil
		}
		return "", fmt.Errorf("configured unity CLI %q does not exist", explicit)
	}
	self, _ := os.Executable()
	shimDir := home.BinDir()
	names := []string{"unity"}
	if runtime.GOOS == "windows" {
		names = []string{"unity.exe", "unity.cmd", "unity.bat"}
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" || samePath(dir, shimDir) {
			continue
		}
		for _, n := range names {
			p := filepath.Join(dir, n)
			if !fileExists(p) || isSelf(p, self) {
				continue
			}
			return p, nil
		}
	}
	for _, p := range defaultLocations() {
		if fileExists(p) {
			return p, nil
		}
	}
	return "", errors.New("could not find the real unity CLI; install it or run `upool config set unityPath <path>`")
}

func defaultLocations() []string {
	h, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "windows":
		return []string{filepath.Join(os.Getenv("LOCALAPPDATA"), "Unity", "bin", "unity.exe")}
	default:
		return []string{filepath.Join(h, ".local", "bin", "unity"), "/usr/local/bin/unity"}
	}
}

func isSelf(p, self string) bool {
	if self == "" {
		return false
	}
	a, err1 := os.Stat(p)
	b, err2 := os.Stat(self)
	return err1 == nil && err2 == nil && os.SameFile(a, b)
}

func samePath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// Env returns the environment for child unity processes.
func Env() []string {
	return append(os.Environ(), InShimEnv+"=1", "UNITY_NO_UPDATE_CHECK=1", "UNITY_NO_CONSENT_PROMPT=1")
}

// Result is the captured outcome of one unity invocation.
type Result struct {
	Stdout, Stderr []byte
	Code           int
	Err            error // set by callers that turn a failed retry into a result
}

// Run executes unity with args and captures its output.
func (c *Client) Run(ctx context.Context, args ...string) Result {
	cmd := exec.CommandContext(ctx, c.Path, args...)
	cmd.Env = Env()
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	res := Result{Stdout: out.Bytes(), Stderr: errb.Bytes()}
	var ee *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		res.Code = ee.ExitCode()
	default:
		res.Code = 1
		res.Stderr = append(res.Stderr, []byte(err.Error())...)
	}
	return res
}

// Envelope is the CLI's machine-readable failure document.
type Envelope struct {
	Success *bool `json:"success"`
	Errors  []struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
	Data json.RawMessage `json:"data"`
}

// ParseEnvelope decodes out as an envelope; ok is false when it is not one.
func ParseEnvelope(out []byte) (env Envelope, ok bool) {
	if err := json.Unmarshal(bytes.TrimSpace(out), &env); err != nil || env.Success == nil {
		return Envelope{}, false
	}
	return env, true
}

// FirstError returns the code and message of the first envelope error.
func (e Envelope) FirstError() (string, string) {
	if len(e.Errors) == 0 {
		return "", ""
	}
	return e.Errors[0].Code, e.Errors[0].Message
}

// EditorState is the live state reported by the `editor status` command.
type EditorState struct {
	Reachable    bool   `json:"reachable"`
	Status       string `json:"status"`
	Compiling    bool   `json:"compiling"`
	DomainReload bool   `json:"domainReloadInProgress"`
	PlayMode     string `json:"playMode"`
	ErrCode      string `json:"errorCode,omitempty"`
	ErrMessage   string `json:"errorMessage,omitempty"`
}

// Ready reports whether the editor can take commands now. The Pipeline
// reports status "compiling", "reloading", "playing" or "ready"; Play mode
// counts as ready, since commands are what drive it.
func (s EditorState) Ready() bool {
	return s.Reachable && s.Status != "compiling" && s.Status != "reloading" && !s.Compiling && !s.DomainReload
}

// Idle reports whether the editor is ready and not in Play mode.
func (s EditorState) Idle() bool {
	return s.Ready() && (s.PlayMode == "" || s.PlayMode == "stopped")
}

// EditorStatus asks the editor of root for its state. It is fast (~0.1 s) and
// is how upool tells "no editor", "busy" and "ready" apart.
func (c *Client) EditorStatus(root string) EditorState {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res := c.Run(ctx, "command", "editor status", "--project-path", root, "--format", "json", "--no-banner", "--timeout", "10")
	if env, ok := ParseEnvelope(res.Stdout); ok && !*env.Success {
		code, msg := env.FirstError()
		return EditorState{ErrCode: code, ErrMessage: msg}
	}
	var st EditorState
	if res.Code != 0 || json.Unmarshal(bytes.TrimSpace(res.Stdout), &st) != nil {
		return EditorState{ErrCode: "UNREADABLE", ErrMessage: strings.TrimSpace(string(res.Stderr) + string(res.Stdout))}
	}
	st.Reachable = true
	return st
}

// IsNotRunning reports whether output says no editor could be found for the
// project. That error is raised before anything is sent, so the command can
// safely be retried once the editor is back.
func IsNotRunning(out ...[]byte) bool {
	for _, b := range out {
		if bytes.Contains(b, []byte("EDITOR_NOT_RUNNING")) || bytes.Contains(b, []byte("No Pipeline instance found")) {
			return true
		}
	}
	return false
}

// Instance is one entry of `unity status`.
type Instance struct {
	Port        int    `json:"port"`
	ProjectPath string `json:"projectPath"`
	PID         int    `json:"pid"`
	State       string `json:"state"`
	Role        string `json:"role"`
	Version     string `json:"editorVersion"`
}

// Instances lists running editors with a Pipeline server (slow, ~1 s).
func (c *Client) Instances() ([]Instance, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res := c.Run(ctx, "status", "--format", "json", "--no-banner")
	var doc struct {
		Success bool `json:"success"`
		Data    struct {
			Instances []Instance `json:"instances"`
		} `json:"data"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(res.Stdout), &doc); err != nil {
		return nil, fmt.Errorf("unity status: %v", err)
	}
	return doc.Data.Instances, nil
}

// PipelineEditor is one entry of `unity pipeline editors`.
type PipelineEditor struct {
	ProjectPath string `json:"projectPath"`
	PID         int    `json:"pid"`
	IsRunning   bool   `json:"isRunning"`
	HasPipeline bool   `json:"hasPipelinePackage"`
	SafeMode    *struct {
		Detected bool `json:"detected"`
	} `json:"safeMode"`
}

// InSafeMode reports whether the editor booted into Safe Mode.
func (p PipelineEditor) InSafeMode() bool { return p.SafeMode != nil && p.SafeMode.Detected }

// PipelineEditors lists every running editor, including ones in Safe Mode
// (slow, ~3 s).
func (c *Client) PipelineEditors() ([]PipelineEditor, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	res := c.Run(ctx, "pipeline", "editors", "--format", "json", "--no-banner")
	var doc struct {
		Data struct {
			Instances []PipelineEditor `json:"instances"`
		} `json:"data"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(res.Stdout), &doc); err != nil {
		return nil, fmt.Errorf("unity pipeline editors: %v", err)
	}
	return doc.Data.Instances, nil
}

// EditorInstallDir returns the install directory of an editor version.
func (c *Client) EditorInstallDir(version string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	res := c.Run(ctx, "editors", "path", version, "--format", "json", "--no-banner")
	var doc struct {
		Success bool `json:"success"`
		Data    struct {
			Path string `json:"path"`
		} `json:"data"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(res.Stdout), &doc); err != nil || !doc.Success || doc.Data.Path == "" {
		return "", fmt.Errorf("Unity %s is not installed (unity editors path %s failed); install it with `unity install %s`", version, version, version)
	}
	return doc.Data.Path, nil
}

// EditorExecutable returns the editor binary inside an install directory.
func EditorExecutable(installDir string) string {
	switch runtime.GOOS {
	case "windows":
		return filepath.Join(installDir, "Editor", "Unity.exe")
	case "darwin":
		return filepath.Join(installDir, "Unity.app", "Contents", "MacOS", "Unity")
	default:
		return filepath.Join(installDir, "Editor", "Unity")
	}
}

// Quit asks the editor of root to quit. unsaved is "save" or "discard" to
// handle unsaved scene and prefab changes; with "" the editor refuses to quit
// while it has any (and while it is in Play mode).
func (c *Client) Quit(root string, unsaved string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	args := []string{"command", "editor quit", "--project-path", root, "--format", "json", "--no-banner"}
	if unsaved != "" {
		args = append(args, "--"+unsaved, "true")
	}
	res := c.Run(ctx, args...)
	if env, ok := ParseEnvelope(res.Stdout); ok && !*env.Success {
		code, msg := env.FirstError()
		return fmt.Errorf("%s: %s", code, msg)
	}
	if res.Code != 0 {
		msg := strings.TrimSpace(string(res.Stderr))
		msg = strings.TrimPrefix(msg, "error: ")
		msg = strings.TrimPrefix(msg, "Command 'editor quit' failed: ")
		if msg == "" {
			msg = fmt.Sprintf("editor quit exited %d", res.Code)
		}
		return errors.New(msg)
	}
	return nil
}
