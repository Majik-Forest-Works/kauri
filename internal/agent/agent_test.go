package agent

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite golden files")

func testSpec() Spec {
	return Spec{
		Label:   Label,
		Program: "/opt/homebrew/bin/kauri",
		Args:    []string{"sync", "--scheduled"},
		Every:   CheckEvery,
		Env: map[string]string{
			"PATH":             "/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin",
			"KAURI_CONFIG_DIR": "/Users/me/.config/kauri",
		},
		LogFile: "/Users/me/Library/Logs/kauri/launchd.log",
	}
}

func TestPlistGolden(t *testing.T) {
	got, err := Plist(testSpec())
	if err != nil {
		t.Fatal(err)
	}
	golden := filepath.Join("testdata", "kauri.plist")
	if *update {
		os.MkdirAll("testdata", 0o755)
		os.WriteFile(golden, got, 0o644)
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("plist differs from %s:\n%s", golden, got)
	}
}

func TestPlistEscapesAndRoundTrips(t *testing.T) {
	spec := testSpec()
	spec.Program = "/Users/me/Tools & Things/<kauri>"
	spec.Every = 90 * time.Minute
	data, err := Plist(spec)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "Tools &amp; Things/&lt;kauri&gt;") {
		t.Errorf("program path not escaped:\n%s", data)
	}
	inst, err := ParsePlist(data)
	if err != nil {
		t.Fatal(err)
	}
	if inst.Program != spec.Program || inst.Every != spec.Every ||
		strings.Join(inst.Args, " ") != "sync --scheduled" || inst.Env["PATH"] != spec.Env["PATH"] {
		t.Errorf("round trip = %+v", inst)
	}
}

func TestPlistRejectsIncompleteSpec(t *testing.T) {
	spec := testSpec()
	spec.Program = ""
	if _, err := Plist(spec); err == nil {
		t.Error("expected an error")
	}
}

// fakeLaunchctl simulates launchd, including a bootstrap that fails once
// right after a bootout, as the real one sometimes does.
type fakeLaunchctl struct {
	loaded         map[string]string // label => plist path
	calls          []string
	failNextLoad   bool
	bootstrapFails int
}

func (f *fakeLaunchctl) Bootstrap(_ context.Context, plist string) error {
	f.calls = append(f.calls, "bootstrap")
	if f.failNextLoad {
		f.failNextLoad = false
		f.bootstrapFails++
		return errors.New("Bootstrap failed: 5: Input/output error")
	}
	f.loaded[Label] = plist
	return nil
}

func (f *fakeLaunchctl) Bootout(_ context.Context, label string) error {
	f.calls = append(f.calls, "bootout")
	delete(f.loaded, label)
	f.failNextLoad = true
	return nil
}

func (f *fakeLaunchctl) Print(_ context.Context, label string) (string, error) {
	if _, ok := f.loaded[label]; !ok {
		return "", ErrNotLoaded
	}
	return samplePrint, nil
}

const samplePrint = `gui/501/com.majikforestworks.kauri = {
	active count = 0
	path = /Users/me/Library/LaunchAgents/com.majikforestworks.kauri.plist
	type = LaunchAgent
	state = not running

	program = /opt/homebrew/bin/kauri
	arguments = {
		/opt/homebrew/bin/kauri
		sync
		--scheduled
	}

	runs = 3
	last exit code = 0

	environment = {
		state = should-not-win
	}
	run interval = 3600 seconds
}
`

func TestInstallStatusUninstall(t *testing.T) {
	fake := &fakeLaunchctl{loaded: map[string]string{}}
	dir := t.TempDir()
	m := &Manager{Label: Label, PlistPath: filepath.Join(dir, "LaunchAgents", Label+".plist"), Launchctl: fake}
	ctx := context.Background()
	spec := testSpec()
	spec.LogFile = filepath.Join(dir, "Logs", "launchd.log")

	st, err := m.Status(ctx)
	if err != nil || st.Installed || st.Loaded {
		t.Fatalf("status before install = %+v, %v", st, err)
	}

	if err := m.Install(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(spec.LogFile)); err != nil {
		t.Error("log directory not created")
	}
	st, err = m.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Installed || !st.Loaded || st.Running || st.Runs != 3 || st.LastExitCode != "0" {
		t.Errorf("status after install = %+v", st)
	}
	if st.Plist.Program != spec.Program || st.Plist.Every != CheckEvery {
		t.Errorf("plist read back = %+v", st.Plist)
	}

	// Reinstalling unloads first, then survives launchd's transient failure.
	spec.Every = 30 * time.Minute
	if err := m.Install(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if fake.bootstrapFails != 1 {
		t.Errorf("expected one transient bootstrap failure, got %d", fake.bootstrapFails)
	}
	if st, _ := m.Status(ctx); st.Plist.Every != 30*time.Minute {
		t.Errorf("interval after reinstall = %v", st.Plist.Every)
	}

	if err := m.Uninstall(ctx); err != nil {
		t.Fatal(err)
	}
	st, _ = m.Status(ctx)
	if st.Installed || st.Loaded {
		t.Errorf("status after uninstall = %+v", st)
	}
	if err := m.Uninstall(ctx); err != nil {
		t.Errorf("second uninstall: %v", err)
	}
}

func TestParsePrint(t *testing.T) {
	f := parsePrint(samplePrint)
	if f["state"] != "not running" || f["runs"] != "3" || f["last exit code"] != "0" {
		t.Errorf("fields = %v", f)
	}
}

func TestProgramFor(t *testing.T) {
	if _, err := programFor("/private/var/folders/x/T/go-build123/b001/exe/kauri"); err == nil {
		t.Error("go run binary accepted")
	}
	if got, _ := programFor("/Users/me/go/bin/kauri"); got != "/Users/me/go/bin/kauri" {
		t.Errorf("plain path changed to %s", got)
	}

	prefix := t.TempDir()
	cellar := filepath.Join(prefix, "Cellar", "kauri", "1.0.0", "bin", "kauri")
	link := filepath.Join(prefix, "bin", "kauri")
	os.MkdirAll(filepath.Dir(cellar), 0o755)
	os.MkdirAll(filepath.Dir(link), 0o755)
	os.WriteFile(cellar, nil, 0o755)
	os.Symlink(cellar, link)
	if got, _ := programFor(cellar); got != link {
		t.Errorf("Homebrew path = %s, want %s", got, link)
	}
}

func TestSearchPath(t *testing.T) {
	p := SearchPath()
	if !strings.HasSuffix(p, "/usr/bin:/bin:/usr/sbin:/sbin") {
		t.Errorf("SearchPath = %s", p)
	}
	seen := map[string]bool{}
	for _, d := range strings.Split(p, ":") {
		if seen[d] {
			t.Errorf("duplicate %s in %s", d, p)
		}
		seen[d] = true
	}
}
