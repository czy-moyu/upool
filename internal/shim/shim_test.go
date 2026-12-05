package shim

import (
	"reflect"
	"testing"
)

func TestParse(t *testing.T) {
	t.Setenv("UNITY_FORMAT", "")
	cases := []struct {
		argv     []string
		sub      string
		format   string
		explicit string
		port     bool
		follow   bool
	}{
		{[]string{"command", "editor status"}, "command", "", "", false, false},
		{[]string{"--format", "json", "cmd", "editor status"}, "command", "json", "", false, false},
		{[]string{"--format=ndjson", "command", "x", "--project-path", "D:/p"}, "command", "ndjson", "D:/p", false, false},
		{[]string{"command", "x", "--port", "7802"}, "command", "", "", true, false},
		{[]string{"command", "x", "--pid=42", "--json"}, "command", "json", "", true, false},
		{[]string{"command", "console.logs", "--follow"}, "command", "", "", false, true},
		{[]string{"test", "--mode", "EditMode", "D:/proj"}, "test", "", "", false, false},
		{[]string{"--version"}, "", "", "", false, false},
	}
	for _, c := range cases {
		a := Parse(c.argv)
		if a.Sub != c.sub || a.Format != c.format || a.Explicit != c.explicit || a.HasPort != c.port || a.Follow != c.follow {
			t.Errorf("Parse(%q) = sub %q format %q explicit %q port %v follow %v", c.argv, a.Sub, a.Format, a.Explicit, a.HasPort, a.Follow)
		}
	}
}

func TestParseFormatFromEnv(t *testing.T) {
	t.Setenv("UNITY_FORMAT", "json")
	if a := Parse([]string{"command", "x"}); a.Format != "json" {
		t.Fatalf("format %q, want json from UNITY_FORMAT", a.Format)
	}
	if a := Parse([]string{"command", "x", "--format", "text"}); a.Format != "text" {
		t.Fatalf("flag should beat env, got %q", a.Format)
	}
}

func TestWithProjectPath(t *testing.T) {
	a := Parse([]string{"--format", "json", "command", "editor status", "--timeout", "5"})
	got := a.WithProjectPath("D:/wt")
	want := []string{"--format", "json", "command", "--project-path", "D:/wt", "editor status", "--timeout", "5"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q want %q", got, want)
	}
	b := Parse([]string{"command", "x", "--project-path", "E:/other"})
	if got := b.WithProjectPath("D:/wt"); !reflect.DeepEqual(got, b.All) {
		t.Fatalf("explicit path must be kept, got %q", got)
	}
}

func TestIsScreenCapture(t *testing.T) {
	yes := [][]string{
		{"command", "capture game_view", "--output-path", "a.png"},
		{"command", "capture game_view", "--source", "screen"},
	}
	no := [][]string{
		{"command", "capture game_view", "--source", "camera"},
		{"command", "capture game_view", "--source=camera"},
		{"command", "editor status"},
		{"list"},
	}
	for _, v := range yes {
		if !Parse(v).IsScreenCapture() {
			t.Errorf("%q should be a screen capture", v)
		}
	}
	for _, v := range no {
		if Parse(v).IsScreenCapture() {
			t.Errorf("%q should not be a screen capture", v)
		}
	}
}

func TestTestProjectArg(t *testing.T) {
	cases := map[string][]string{
		"D:/proj": {"test", "--mode", "EditMode", "D:/proj", "--filter", "X"},
		"":        {"test", "--mode", "PlayMode"},
		"P":       {"test", "P"},
		"Q":       {"test", "--format=json", "-o", "out.xml", "Q"},
	}
	for want, argv := range cases {
		if got := testProjectArg(argv, 0); got != want {
			t.Errorf("testProjectArg(%q) = %q, want %q", argv, got, want)
		}
	}
}

func TestOutputPathAndGameViewCapture(t *testing.T) {
	a := Parse([]string{"command", "capture game_view", "--source", "camera", "--output-path=shots/x.png"})
	if a.Output != "shots/x.png" || !a.IsGameViewCapture() || a.IsScreenCapture() {
		t.Fatalf("parsed %+v", a)
	}
}

func TestRouted(t *testing.T) {
	cases := []struct {
		argv []string
		want bool
	}{
		{[]string{"command", "editor status"}, true},
		{[]string{"--format", "json", "command", "editor status"}, true},
		{[]string{"test", "."}, true},
		{[]string{"mcp"}, true},
		{[]string{"mcp", "--project-path", "x"}, true},
		{[]string{"mcp", "configure", "claude"}, false},
		{[]string{"list"}, false},
		{[]string{"editor", "list"}, false},
		{[]string{"status"}, false},
		{[]string{"--version"}, false},
		{nil, false},
	}
	for _, c := range cases {
		if got := Parse(c.argv).Routed(); got != c.want {
			t.Errorf("%q: Routed() = %v, want %v", c.argv, got, c.want)
		}
	}
}
