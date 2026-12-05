package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	o, err := parse([]string{"D:/p", "--force", "-n", "5", "--from=X"}, "--force --quiet", "-n --from")
	if err != nil {
		t.Fatal(err)
	}
	if !o.has("--force") || o.has("--quiet") || o.vals["-n"] != "5" || o.vals["--from"] != "X" || len(o.pos) != 1 || o.pos[0] != "D:/p" {
		t.Fatalf("parsed %+v", o)
	}
	if _, err := parse([]string{"--nope"}, "--force", ""); err == nil {
		t.Fatal("unknown flag accepted")
	}
	if _, err := parse([]string{"-n"}, "", "-n"); err == nil {
		t.Fatal("missing value accepted")
	}
}

func TestAddPackage(t *testing.T) {
	cases := map[string]string{
		"lf":    "{\n  \"dependencies\": {\n    \"com.unity.pipeline\": \"1.0.0\"\n  }\n}\n",
		"crlf":  "{\r\n    \"dependencies\": {\r\n        \"com.unity.pipeline\": \"1.0.0\"\r\n    }\r\n}\r\n",
		"empty": "{\n  \"dependencies\": {}\n}\n",
	}
	for name, manifest := range cases {
		root := t.TempDir()
		os.MkdirAll(filepath.Join(root, "Packages"), 0o755)
		path := filepath.Join(root, "Packages", "manifest.json")
		os.WriteFile(path, []byte(manifest), 0o644)
		changed, err := addPackage(root)
		if err != nil || !changed {
			t.Fatalf("%s: %v %v", name, changed, err)
		}
		data, _ := os.ReadFile(path)
		var doc struct{ Dependencies map[string]string }
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatalf("%s: invalid JSON %v\n%s", name, err, data)
		}
		if !strings.HasPrefix(doc.Dependencies[PackageName], PackageURL) {
			t.Fatalf("%s: package missing\n%s", name, data)
		}
		if name == "crlf" && strings.Contains(strings.ReplaceAll(string(data), "\r\n", ""), "\n") {
			t.Fatalf("crlf: line endings mixed\n%q", data)
		}
		if changed, _ := addPackage(root); changed {
			t.Fatalf("%s: second add must be a no-op", name)
		}
	}
}
