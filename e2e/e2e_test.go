//go:build e2e

// Package e2e drives real Unity editors through upool on a scratch project.
//
//	UPOOL_E2E_UNITY=6000.3.16f1 go test -tags e2e -v -timeout 60m ./e2e
//
// Needs the unity CLI, that editor version and git. Everything happens in a
// scratch directory (UPOOL_E2E_DIR, default <tmp>/upool-e2e) with its own
// UPOOL_HOME, so the machine's real upool state and PATH are left alone.
package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/czy-moyu/upool/internal/capture"
)

type harness struct {
	t      *testing.T
	dir    string // scratch directory
	repo   string // git repository; the Unity project is repo/Game
	home   string // UPOOL_HOME
	upool  string // upool binary
	shim   string // installed unity shim
	editor string // Unity editor binary
	shots  string
}

func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func (h *harness) game(wt string) string {
	if wt == "" {
		return filepath.Join(h.repo, "Game")
	}
	return filepath.Join(h.repo, ".cindy-worktrees", wt, "Game")
}

type result struct {
	stdout, stderr string
	code           int
	took           time.Duration
}

func (r result) String() string {
	return fmt.Sprintf("exit %d after %s\nstdout:\n%s\nstderr:\n%s", r.code, r.took.Round(time.Millisecond), r.stdout, r.stderr)
}

// run executes a command in dir with the harness environment plus extra.
func (h *harness) run(dir string, extra []string, name string, args ...string) result {
	h.t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(),
		"UPOOL_HOME="+h.home,
		"PATH="+filepath.Join(h.home, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
		"UNITY_NO_UPDATE_CHECK=1"), extra...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	start := time.Now()
	err := cmd.Run()
	r := result{stdout: out.String(), stderr: errb.String(), took: time.Since(start)}
	if ee, ok := err.(*exec.ExitError); ok {
		r.code = ee.ExitCode()
	} else if err != nil {
		h.t.Fatalf("%s %v: %v", name, args, err)
	}
	return r
}

// unity runs the shim in worktree wt ("" is the main worktree).
func (h *harness) unity(wt string, extra []string, args ...string) result {
	h.t.Helper()
	return h.run(h.game(wt), extra, h.shim, args...)
}

func (h *harness) mustUnity(wt string, args ...string) result {
	h.t.Helper()
	r := h.unity(wt, nil, args...)
	if r.code != 0 {
		h.t.Fatalf("unity %v in %q failed: %s", args, wt, r)
	}
	return r
}

func (h *harness) upoolCmd(wt string, extra []string, args ...string) result {
	h.t.Helper()
	return h.run(h.game(wt), extra, h.upool, args...)
}

func (h *harness) git(args ...string) {
	h.t.Helper()
	r := h.run(h.repo, nil, "git", append([]string{"-c", "user.email=e2e@upool", "-c", "user.name=e2e"}, args...)...)
	if r.code != 0 {
		h.t.Fatalf("git %v: %s", args, r)
	}
}

type statusDoc struct {
	MaxEditors int `json:"maxEditors"`
	Managed    int `json:"managed"`
	Editors    []struct {
		Root     string `json:"root"`
		PID      int    `json:"pid"`
		State    string `json:"state"`
		PlayMode string `json:"playMode"`
	} `json:"editors"`
}

func (h *harness) status() statusDoc {
	h.t.Helper()
	r := h.upoolCmd("", nil, "status", "--json")
	var doc statusDoc
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		h.t.Fatalf("upool status --json: %v\n%s", err, r)
	}
	return doc
}

func (h *harness) running(wt string) bool {
	for _, e := range h.status().Editors {
		if strings.EqualFold(filepath.Clean(e.Root), filepath.Clean(h.game(wt))) && e.State == "running" {
			return true
		}
	}
	return false
}

func setup(t *testing.T) *harness {
	version := os.Getenv("UPOOL_E2E_UNITY")
	if version == "" {
		t.Skip("set UPOOL_E2E_UNITY to an installed editor version, e.g. 6000.3.16f1")
	}
	dir := os.Getenv("UPOOL_E2E_DIR")
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "upool-e2e")
	}
	_ = os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, dir: dir, repo: filepath.Join(dir, "repo"), home: filepath.Join(dir, "home"), shots: filepath.Join(dir, "shots")}
	h.upool = filepath.Join(dir, "build", exe("upool"))
	h.shim = filepath.Join(h.home, "bin", exe("unity"))
	os.MkdirAll(h.shots, 0o755)

	modRoot, _ := filepath.Abs("..")
	if r := h.run(modRoot, nil, "go", "build", "-o", h.upool, "./cmd/upool"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	if r := h.run(dir, nil, h.upool, "shim", "install"); r.code != 0 {
		t.Fatalf("shim install: %s", r)
	}
	t.Cleanup(func() {
		r := h.run(dir, nil, h.upool, "down", "--all", "--force")
		t.Logf("cleanup: %s", strings.TrimSpace(r.stdout))
	})

	// The real CLI tells us where the editor is installed.
	r := h.run(dir, []string{"UPOOL_IN_SHIM=1"}, "unity", "editors", "path", version, "--format", "json", "--no-banner")
	var doc struct {
		Data struct{ Path string } `json:"data"`
	}
	if json.Unmarshal([]byte(r.stdout), &doc) != nil || doc.Data.Path == "" {
		t.Fatalf("Unity %s is not installed: %s", version, r)
	}
	switch runtime.GOOS {
	case "windows":
		h.editor = filepath.Join(doc.Data.Path, "Editor", "Unity.exe")
	case "darwin":
		h.editor = filepath.Join(doc.Data.Path, "Unity.app", "Contents", "MacOS", "Unity")
	default:
		h.editor = filepath.Join(doc.Data.Path, "Editor", "Unity")
	}

	game := h.game("")
	t.Logf("creating a scratch Unity %s project in %s", version, game)
	if r := h.run(dir, nil, h.editor, "-batchmode", "-quit", "-createProject", game, "-logFile", filepath.Join(dir, "create.log")); r.code != 0 {
		t.Fatalf("create project: %s", r)
	}
	addDependencies(t, game)
	os.MkdirAll(filepath.Join(game, "Assets", "Editor"), 0o755)
	os.WriteFile(filepath.Join(game, "Assets", "Editor", "E2ESetup.cs"), []byte(setupScript), 0o644)
	// Unity sometimes crashes while shutting down after -executeMethod; the
	// scene file is what matters.
	h.run(dir, nil, h.editor, "-batchmode", "-quit", "-projectPath", game, "-executeMethod", "E2ESetup.Run", "-logFile", filepath.Join(dir, "setup.log"))
	if _, err := os.Stat(filepath.Join(game, "Assets", "Main.unity")); err != nil {
		t.Fatalf("scene setup failed, see %s", filepath.Join(dir, "setup.log"))
	}

	os.WriteFile(filepath.Join(h.repo, ".gitignore"), []byte("/.cindy-worktrees/\nGame/[Ll]ibrary/\nGame/[Tt]emp/\nGame/[Ll]ogs/\nGame/[Uu]ser[Ss]ettings/\n*.csproj\n*.sln\n"), 0o644)
	h.git("init", "-q", "-b", "main")
	if r := h.upoolCmd("", nil, "init"); r.code != 0 {
		t.Fatalf("upool init: %s", r)
	}
	h.git("add", "-A")
	h.git("commit", "-q", "-m", "scratch game")
	for _, wt := range []string{"a", "b", "c", "d"} {
		h.git("worktree", "add", "-q", filepath.Join(h.repo, ".cindy-worktrees", wt), "-b", "wt-"+wt)
	}
	return h
}

func addDependencies(t *testing.T, game string) {
	path := filepath.Join(game, "Packages", "manifest.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	deps := m["dependencies"].(map[string]any)
	pipeline := os.Getenv("UPOOL_E2E_PIPELINE")
	if pipeline == "" {
		pipeline = "1.0.1"
	}
	pkg, _ := filepath.Abs("../unity-package")
	deps["com.unity.pipeline"] = pipeline
	deps["com.unity.ugui"] = "2.0.0"
	deps["io.github.czy-moyu.upool"] = "file:" + filepath.ToSlash(pkg)
	out, _ := json.MarshalIndent(m, "", "  ")
	if err := os.WriteFile(path, append(out, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

const openScene = `UnityEditor.SceneManagement.EditorSceneManager.OpenScene("Assets/Main.unity"); return "ok";`

func TestE2E(t *testing.T) {
	h := setup(t)

	t.Run("main worktree is refused", func(t *testing.T) {
		h.t = t
		r := h.unity("", nil, "command", "editor status", "--format", "json")
		if r.code != 2 || !strings.Contains(r.stdout, "UPOOL_MAIN_WORKTREE") {
			t.Fatalf("want UPOOL_MAIN_WORKTREE: %s", r)
		}
	})

	t.Run("port targeting is refused", func(t *testing.T) {
		h.t = t
		r := h.unity("a", nil, "command", "editor status", "--port", "7801")
		if r.code != 2 || !strings.Contains(r.stderr, "--port") {
			t.Fatalf("want a port refusal: %s", r)
		}
	})

	t.Run("first command starts a seeded editor", func(t *testing.T) {
		h.t = t
		r := h.mustUnity("a", "command", "editor status", "--result-only")
		if !strings.Contains(r.stderr, "copying a warm Library") || !strings.Contains(r.stdout, `"ready"`) {
			t.Fatalf("expected a seeded start: %s", r)
		}
		t.Logf("lazy start took %s", r.took.Round(time.Second))
		if !h.running("a") {
			t.Fatal("editor a is not running after the command exited")
		}
	})

	t.Run("play mode, frame cap and screenshots", func(t *testing.T) {
		h.t = t
		h.mustUnity("a", "command", "script eval", "--code", openScene)
		h.mustUnity("a", "command", "editor.playmode", "start")
		frame := `return UnityEngine.Time.frameCount + " " + UnityEngine.Time.realtimeSinceStartup.ToString(System.Globalization.CultureInfo.InvariantCulture);`
		sample := func() (float64, float64) {
			out := strings.Trim(strings.TrimSpace(h.mustUnity("a", "command", "script eval", "--code", frame, "--result-only").stdout), `"`)
			f := strings.Fields(out)
			if len(f) != 2 {
				t.Fatalf("unexpected eval output %q", out)
			}
			a, _ := strconv.ParseFloat(f[0], 64)
			b, _ := strconv.ParseFloat(f[1], 64)
			return a, b
		}
		f1, t1 := sample()
		time.Sleep(4 * time.Second)
		f2, t2 := sample()
		fps := (f2 - f1) / (t2 - t1)
		t.Logf("Play mode runs at %.0f fps", fps)
		if fps < 40 || fps > 80 {
			t.Errorf("frame rate %.0f, want about 60 (is the upool package installed?)", fps)
		}
		for _, src := range []string{"screen", "camera"} {
			out := filepath.Join(h.shots, "a_"+src+".png")
			h.mustUnity("a", "command", "capture game_view", "--source", src, "--output-path", out, "--width", "540", "--height", "960")
			data, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			if f, _ := capture.CyanFraction(data); f > capture.PlaceholderThreshold {
				t.Errorf("%s capture is %.0f%% placeholder cyan: %s", src, f*100, out)
			}
		}
		h.mustUnity("a", "command", "editor.playmode", "stop")
	})

	t.Run("parallel commands share one editor per worktree", func(t *testing.T) {
		h.t = t
		type done struct {
			wt string
			r  result
		}
		ch := make(chan done)
		for _, wt := range []string{"b", "b", "b", "c"} {
			go func(wt string) { ch <- done{wt, h.unity(wt, nil, "command", "editor status", "--result-only")} }(wt)
		}
		starts := map[string]int{}
		for i := 0; i < 4; i++ {
			d := <-ch
			if d.r.code != 0 {
				t.Fatalf("%s: %s", d.wt, d.r)
			}
			starts[d.wt] += strings.Count(d.r.stderr, "starting a headless")
		}
		if starts["b"] != 1 || starts["c"] != 1 {
			t.Fatalf("editor starts per worktree: %v, want one each", starts)
		}
	})

	t.Run("a full pool queues, then evicts an idle editor", func(t *testing.T) {
		h.t = t
		for _, wt := range []string{"a", "b", "c"} {
			h.mustUnity(wt, "command", "script eval", "--code", openScene)
			h.mustUnity(wt, "command", "editor.playmode", "start")
		}
		cap3 := []string{"UPOOL_MAX_EDITORS=3", "UPOOL_EVICT_MIN_IDLE=0"}
		ch := make(chan result)
		go func() { ch <- h.unity("d", cap3, "command", "editor status", "--result-only") }()
		time.Sleep(10 * time.Second)
		select {
		case r := <-ch:
			t.Fatalf("d should wait while every editor is in Play mode: %s", r)
		default:
		}
		h.mustUnity("b", "command", "editor.playmode", "stop")
		r := <-ch
		if r.code != 0 || !strings.Contains(r.stderr, "slots are busy") || !strings.Contains(r.stderr, "stopped the idle editor") {
			t.Fatalf("expected queue then eviction: %s", r)
		}
		if h.running("b") || !h.running("d") {
			t.Fatal("b should have been evicted for d")
		}
		for _, wt := range []string{"a", "c"} {
			h.mustUnity(wt, "command", "editor.playmode", "stop")
		}
	})

	t.Run("a clean stop saves a snapshot in the background", func(t *testing.T) {
		h.t = t
		// b was stopped cleanly to make room for d, which starts an
		// automatic snapshot of b's Library.
		deadline := time.Now().Add(5 * time.Minute)
		for {
			metas, _ := filepath.Glob(filepath.Join(h.home, "snapshots", "*", "*", "snapshot.json"))
			busy, _ := filepath.Glob(filepath.Join(h.home, "snapshotting", "*.pid"))
			if len(metas) > 0 && len(busy) == 0 {
				break
			}
			if time.Now().After(deadline) {
				log, _ := os.ReadFile(filepath.Join(h.home, "logs", "snapshots.log"))
				t.Fatalf("no automatic snapshot after b stopped (metas %v, busy %v)\n%s", metas, busy, log)
			}
			time.Sleep(2 * time.Second)
		}
		h.git("worktree", "add", "-q", filepath.Join(h.repo, ".cindy-worktrees", "e"), "-b", "wt-e")
		r := h.upoolCmd("e", nil, "seed", "--info")
		if r.code != 0 || !strings.Contains(r.stdout, "wt-b @") || !strings.Contains(r.stdout, "(auto)") || !strings.Contains(r.stdout, "snapshot") || !strings.Contains(r.stdout, "0 files differ") {
			t.Fatalf("seed --info should list b's automatic snapshot at distance 0: %s", r)
		}
		t.Logf("%s", r.stdout)
	})

	t.Run("unsaved changes block a stop until saved", func(t *testing.T) {
		h.t = t
		dirty := `UnityEditor.SceneManagement.EditorSceneManager.OpenScene("Assets/Main.unity"); new UnityEngine.GameObject("E2EDirty"); UnityEditor.SceneManagement.EditorSceneManager.MarkSceneDirty(UnityEngine.SceneManagement.SceneManager.GetActiveScene()); return "dirty";`
		h.mustUnity("c", "command", "script eval", "--code", dirty)
		if r := h.upoolCmd("c", nil, "down"); r.code == 0 || !strings.Contains(r.stderr, "UPOOL_STOP_REFUSED") {
			t.Fatalf("down with unsaved changes should be refused: %s", r)
		}
		if r := h.upoolCmd("c", nil, "down", "--save"); r.code != 0 {
			t.Fatalf("down --save: %s", r)
		}
		scene, _ := os.ReadFile(filepath.Join(h.game("c"), "Assets", "Main.unity"))
		if !bytes.Contains(scene, []byte("E2EDirty")) {
			t.Fatal("--save did not save the scene")
		}
	})

	t.Run("compile errors at startup are reported", func(t *testing.T) {
		h.t = t
		broken := filepath.Join(h.game("c"), "Assets", "Broken.cs")
		os.WriteFile(broken, []byte("public class Broken { void M() { int x = ; } }\n"), 0o644)
		r := h.unity("c", nil, "command", "editor status", "--format", "json")
		if r.code == 0 || !strings.Contains(r.stdout, "UPOOL_COMPILE_ERRORS") || !strings.Contains(r.stdout, "Broken.cs") {
			t.Fatalf("want UPOOL_COMPILE_ERRORS naming Broken.cs: %s", r)
		}
		os.Remove(broken)
		h.mustUnity("c", "command", "editor status")
	})

	t.Run("editors outlive a killed job", func(t *testing.T) {
		h.t = t
		if runtime.GOOS != "windows" {
			t.Skip("job objects are a Windows feature")
		}
		jobrun := filepath.Join(h.dir, "build", "jobrun.exe")
		modRoot, _ := filepath.Abs("..")
		if r := h.run(modRoot, nil, "go", "build", "-o", jobrun, "./e2e/jobrun"); r.code != 0 {
			t.Fatalf("build jobrun: %s", r)
		}
		h.upoolCmd("", nil, "down", "--all", "--force")
		for wt, mode := range map[string]string{"a": "lenient", "b": "strict"} {
			// jobrun is killed with its own job, so its exit code says nothing.
			r := h.run(h.game(wt), nil, jobrun, mode, h.shim, "command", "editor status", "--result-only")
			if !strings.Contains(r.stdout, `"ready"`) {
				t.Fatalf("%s job: %s", mode, r)
			}
			time.Sleep(3 * time.Second)
			if !h.running(wt) {
				t.Fatalf("the editor started inside a %s job died with the job", mode)
			}
		}
	})

	t.Run("gc and down --all stop everything", func(t *testing.T) {
		h.t = t
		if r := h.upoolCmd("", nil, "down", "--all"); r.code != 0 {
			t.Fatalf("down --all: %s", r)
		}
		if n := h.status().Managed; n != 0 {
			t.Fatalf("%d editors still tracked", n)
		}
	})
}

const setupScript = `using UnityEditor;
using UnityEditor.SceneManagement;
using UnityEngine;
using UnityEngine.UI;

public static class E2ESetup
{
    public static void Run()
    {
        var scene = EditorSceneManager.NewScene(NewSceneSetup.DefaultGameObjects, NewSceneMode.Single);
        var std = Shader.Find("Standard");
        var blue = new Material(std) { color = new Color(0.1f, 0.55f, 1f) };
        AssetDatabase.CreateAsset(blue, "Assets/Blue.mat");
        var orange = new Material(std) { color = new Color(1f, 0.5f, 0.1f) };
        AssetDatabase.CreateAsset(orange, "Assets/Orange.mat");
        var ground = GameObject.CreatePrimitive(PrimitiveType.Cube);
        ground.transform.localScale = new Vector3(4, 0.5f, 4);
        ground.transform.rotation = Quaternion.Euler(0, 30, 0);
        ground.GetComponent<Renderer>().sharedMaterial = blue;
        var ball = GameObject.CreatePrimitive(PrimitiveType.Sphere);
        ball.transform.position = new Vector3(0, 4.5f, 0);
        ball.AddComponent<Rigidbody>();
        ball.GetComponent<Renderer>().sharedMaterial = orange;
        Camera.main.transform.position = new Vector3(0, 2.5f, -9);
        Camera.main.transform.LookAt(new Vector3(0, 1.5f, 0));
        var hud = new GameObject("HUD", typeof(Canvas), typeof(CanvasScaler));
        hud.GetComponent<Canvas>().renderMode = RenderMode.ScreenSpaceOverlay;
        var bar = new GameObject("TopBar", typeof(RectTransform), typeof(Image));
        bar.transform.SetParent(hud.transform, false);
        var rt = bar.GetComponent<RectTransform>();
        rt.anchorMin = new Vector2(0, 1); rt.anchorMax = new Vector2(1, 1); rt.pivot = new Vector2(0.5f, 1); rt.sizeDelta = new Vector2(0, 120);
        bar.GetComponent<Image>().color = new Color(0.85f, 0.1f, 0.2f, 0.9f);
        EditorSceneManager.SaveScene(scene, "Assets/Main.unity");
        AssetDatabase.SaveAssets();
    }
}
`
