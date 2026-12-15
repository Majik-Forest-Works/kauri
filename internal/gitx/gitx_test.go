package gitx

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestClassify(t *testing.T) {
	network := []string{
		"ssh: Could not resolve hostname gitlab.client.com: nodename nor servname provided, or not known\r\nfatal: Could not read from remote repository.",
		"ssh: connect to host github.com port 22: Operation timed out",
		"ssh: connect to host 10.0.0.5 port 22: Connection refused",
		"ssh: connect to host github.com port 22: Network is unreachable",
		"kex_exchange_identification: read: Connection reset by peer",
		"fatal: unable to access 'https://github.com/acme/shop.git/': Could not resolve host: github.com",
		"fatal: unable to access 'https://gitlab.com/x/y.git/': Failed to connect to gitlab.com port 443 after 3 ms: Couldn't connect to server",
		"fatal: unable to access 'https://github.com/x/y/': The requested URL returned error: 503",
	}
	for _, s := range network {
		if Classify(s) != KindNetwork {
			t.Errorf("Classify(%q) = other, want network", s)
		}
	}
	other := []string{
		"git@github.com: Permission denied (publickey).\r\nfatal: Could not read from remote repository.\n\nPlease make sure you have the correct access rights\nand the repository exists.",
		"ERROR: Repository not found.\nfatal: Could not read from remote repository.",
		"fatal: '/tmp/x/origin.git' does not appear to be a git repository",
		"Host key verification failed.\r\nfatal: Could not read from remote repository.",
		"fatal: unable to access 'https://github.com/x/y/': The requested URL returned error: 403",
		"error: unable to write file: No space left on device",
	}
	for _, s := range other {
		if Classify(s) != KindOther {
			t.Errorf("Classify(%q) = network, want other", s)
		}
	}
}

func TestSummary(t *testing.T) {
	tests := map[string]string{
		"git@github.com: Permission denied (publickey).\r\nfatal: Could not read from remote repository.\n\nPlease make sure": "git@github.com: Permission denied (publickey).",
		"ssh: Could not resolve hostname x: nodename nor servname provided\r\nfatal: Could not read from remote repository.":  "ssh: Could not resolve hostname x: nodename nor servname provided",
		"ERROR: Repository not found.\nfatal: Could not read from remote repository.":                                         "ERROR: Repository not found.",
		"Host key verification failed.\r\nfatal: Could not read from remote repository.":                                      "Host key verification failed.",
		"fatal: '/tmp/x' does not appear to be a git repository\nfatal: Could not read from remote repository.":               "'/tmp/x' does not appear to be a git repository",
		"  \n":          "",
		"something odd": "something odd",
	}
	for in, want := range tests {
		if got := Summary(in); got != want {
			t.Errorf("Summary(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestErrorMessage(t *testing.T) {
	e := &Error{Args: []string{"-C", "/x", "fetch", "--prune"}, Stderr: "fatal: boom\n"}
	if got := e.Error(); got != "git fetch: boom" {
		t.Errorf("Error() = %q", got)
	}
}

func TestRunAndIsBareRepo(t *testing.T) {
	r := &Runner{Timeout: 30 * time.Second}
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "mirror.git")

	if r.IsBareRepo(ctx, dir) {
		t.Error("missing directory reported as a bare repo")
	}
	if _, err := r.Run(ctx, "", "init", "--bare", "-q", dir); err != nil {
		t.Fatal(err)
	}
	if !r.IsBareRepo(ctx, dir) {
		t.Error("bare repo not recognised")
	}
	sub := filepath.Join(dir, "objects")
	if r.IsBareRepo(ctx, sub) {
		t.Error("directory inside a bare repo reported as a bare repo")
	}

	work := filepath.Join(t.TempDir(), "work")
	if _, err := r.Run(ctx, "", "init", "-q", work); err != nil {
		t.Fatal(err)
	}
	if r.IsBareRepo(ctx, work) {
		t.Error("non-bare repo reported as bare")
	}

	_, err := r.Run(ctx, dir, "rev-parse", "--verify", "refs/heads/nope")
	if err == nil {
		t.Fatal("expected an error")
	}
	if IsNetwork(err) {
		t.Error("local failure classified as network")
	}
}

func TestRunTimeoutKillsProcessGroup(t *testing.T) {
	t.Setenv("GIT_SSH_COMMAND", "ssh")
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	fake := filepath.Join(dir, "fake-git")
	script := "#!/bin/sh\nsleep 30 &\necho $! > " + pidFile + "\nwait\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	r := &Runner{Git: fake, Timeout: 2 * time.Second}
	start := time.Now()
	_, err := r.Run(context.Background(), "", "fetch")
	if elapsed := time.Since(start); elapsed > 9*time.Second {
		t.Errorf("Run took %s after a 2s timeout", elapsed)
	}
	if !IsNetwork(err) || !strings.Contains(err.Error(), "timed out") {
		t.Errorf("err = %v, want a network timeout", err)
	}

	pid, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	// The grandchild must be gone too.
	deadline := time.Now().Add(2 * time.Second)
	for {
		if exec.Command("kill", "-0", strings.TrimSpace(string(pid))).Run() != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("child process survived the timeout")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestEnv(t *testing.T) {
	t.Setenv("GIT_SSH_COMMAND", "ssh -i ~/.ssh/kauri")
	t.Setenv("GIT_DIR", "/somewhere")
	r := &Runner{}
	env := strings.Join(r.env(false), "\n")
	for _, want := range []string{"GIT_SSH_COMMAND=ssh -i ~/.ssh/kauri -o BatchMode=yes -o ConnectTimeout=30", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C"} {
		if !strings.Contains(env, want) {
			t.Errorf("env lacks %q", want)
		}
	}
	if strings.Contains(env, "GIT_DIR=") {
		t.Error("GIT_DIR leaked into git's environment")
	}
	env = strings.Join(r.env(true), "\n")
	if strings.Contains(env, "BatchMode") || strings.Contains(env, "GIT_TERMINAL_PROMPT") {
		t.Error("interactive env should allow prompts")
	}
}
