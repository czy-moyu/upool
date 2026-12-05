package unitycli

import "testing"

func TestEditorStateReady(t *testing.T) {
	cases := []struct {
		st          EditorState
		ready, idle bool
	}{
		{EditorState{Reachable: true, Status: "ready", PlayMode: "stopped"}, true, true},
		{EditorState{Reachable: true, Status: "playing", PlayMode: "playing"}, true, false},
		{EditorState{Reachable: true, Status: "playing", PlayMode: "paused"}, true, false},
		{EditorState{Reachable: true, Status: "compiling", Compiling: true}, false, false},
		{EditorState{Reachable: true, Status: "reloading", DomainReload: true}, false, false},
		{EditorState{Reachable: false, ErrCode: "EDITOR_NOT_RUNNING"}, false, false},
	}
	for _, c := range cases {
		if c.st.Ready() != c.ready || c.st.Idle() != c.idle {
			t.Errorf("%+v: ready=%v idle=%v, want %v %v", c.st, c.st.Ready(), c.st.Idle(), c.ready, c.idle)
		}
	}
}

func TestIsNotRunning(t *testing.T) {
	if !IsNotRunning(nil, []byte(`{"errors":[{"code":"EDITOR_NOT_RUNNING"}]}`)) {
		t.Fatal("EDITOR_NOT_RUNNING not recognised")
	}
	if IsNotRunning([]byte("all good")) {
		t.Fatal("false positive")
	}
}

func TestParseEnvelope(t *testing.T) {
	env, ok := ParseEnvelope([]byte(`{"success":false,"errors":[{"code":"X","message":"m"}]}`))
	if !ok || *env.Success {
		t.Fatal("envelope not parsed")
	}
	if c, m := env.FirstError(); c != "X" || m != "m" {
		t.Fatalf("first error %q %q", c, m)
	}
	if _, ok := ParseEnvelope([]byte(`{"status":"ready"}`)); ok {
		t.Fatal("a raw result is not an envelope")
	}
}
