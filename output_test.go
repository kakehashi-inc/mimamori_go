package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"unsafe"

	"mimamori/app/models"
	"mimamori/app/modules"
)

// jsonCommands are the ctl commands that have --json.
var jsonCommands = []string{
	"ctl agents list", "ctl agents show",
	"ctl tokens issue", "ctl tokens reissue", "ctl tokens list", "ctl tokens show",
	"ctl rules list", "ctl rules show", "ctl rules history", "ctl rules diff",
	"ctl templates list", "ctl templates show",
	"ctl detections list", "ctl detections show",
	"ctl suppressions list",
	"ctl command-sets list", "ctl command-sets show", "ctl command-sets runs", "ctl command-sets show-run",
	"ctl certs status",
	"ctl history",
}

// requiredArgs returns the command at path with a valid value for each of
// its required arguments and flags.
func requiredArgs(t *testing.T, path []string) []string {
	t.Helper()
	n := findNode(t, readModel(), path)
	args := append([]string{}, path...)
	for _, v := range n.Positional {
		if v.Required {
			args = append(args, filler(v))
		}
	}
	for _, f := range n.Flags {
		if f.Required {
			args = append(args, "--"+f.Name+"="+filler(f.Value))
		}
	}
	return args
}

// --json belongs to the commands that show what the central answers, not
// to ctl: every other command refuses it like any unknown flag.
func TestJSONFlagOfCtlCommands(t *testing.T) {
	var have []string
	for _, leaf := range readModel().Leaves(false) {
		for _, f := range leaf.Flags {
			if f.Name == "json" {
				have = append(have, strings.Join(commandPath(leaf), " "))
			}
		}
	}
	slices.Sort(have)
	want := slices.Sorted(slices.Values(jsonCommands))
	if !slices.Equal(have, want) {
		t.Fatalf("commands with --json:\n%q\nwant\n%q", have, want)
	}
	var cli CLI
	p := testParser(t, &cli, io.Discard)
	if _, err := parseArgs(p, []string{"ctl", "--json", "agents", "list"}); err == nil {
		t.Error("ctl --json accepted")
	}
	n := 0
	for _, leaf := range readModel().Leaves(false) {
		path := commandPath(leaf)
		if path[0] != "ctl" || slices.Contains(jsonCommands, strings.Join(path, " ")) {
			continue
		}
		n++
		args := append(requiredArgs(t, path), "--json")
		if _, err := parseArgs(p, args); err == nil || err.Error() != "unknown flag --json" {
			t.Errorf("%q: %v", args, err)
		}
	}
	if n != 33 {
		t.Fatalf("%d ctl commands without --json, want 33", n)
	}
}

// fakeCentral answers every request of ctl with status and body and keeps
// the body of the last request.
type fakeCentral struct {
	mu     sync.Mutex
	status int
	body   string
	last   []byte
}

func (f *fakeCentral) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last = b
	w.WriteHeader(f.status)
	_, _ = io.WriteString(w, f.body)
}

// lastRequest returns the body of the last request.
func (f *fakeCentral) lastRequest() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last
}

// startFakeCentral starts a fake central for ctl and returns it with the
// data directory whose central it is.
func startFakeCentral(t *testing.T, status int, body string) (*fakeCentral, string) {
	t.Helper()
	f := &fakeCentral{status: status, body: body}
	srv := httptest.NewUnstartedServer(f)
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return f, ctlTestDataDir(t, srv)
}

// indentJSON returns v as ctl prints JSON: indented by two spaces, & < >
// as they are, with a line break at the end.
func indentJSON(t *testing.T, v any) string {
	t.Helper()
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// With --json every command that has it prints the answer of the central
// as it was received (the coded texts and the UTC times included; rules
// history its list of versions) and nothing else.
func TestJSONOutputIsTheAnswer(t *testing.T) {
	answer := `{"at":"2026-01-02T03:04:05Z","value":"mmr_x<&>","message_i18n":{"code":"c"},"versions":[{"version":1,"comment_i18n":{"code":"c"}}]}`
	_, dir := startFakeCentral(t, http.StatusOK, answer)
	var decoded map[string]any
	if err := json.Unmarshal([]byte(answer), &decoded); err != nil {
		t.Fatal(err)
	}
	for _, c := range jsonCommands {
		args := append(append([]string{"--data-dir", dir}, requiredArgs(t, strings.Fields(c))...), "--json")
		out, errOut, code := runMain(t, args...)
		want := indentJSON(t, decoded)
		if c == "ctl rules history" {
			want = indentJSON(t, decoded["versions"])
		}
		if code != 0 || out != want || errOut != "" {
			t.Errorf("%q: exit %d\nstdout %q\nwant   %q\nstderr %q", args, code, out, want, errOut)
		}
	}
}

// A command given --json ends with its error as the JSON object
// {"error": message} on one line of standard error (exit code as without
// --json, nothing on standard output); without --json the error is the line
// "Error: message". A refused --json is an error of the command line.
func TestErrorsUnderJSON(t *testing.T) {
	_, dir := startFakeCentral(t, http.StatusNotFound, `{"error":"agent not found <9>"}`)
	for _, tc := range []struct {
		args    []string
		code    int
		message string
	}{
		{[]string{"--data-dir", t.TempDir(), "ctl", "agents", "list"}, modules.ExitConfig, ""},
		{[]string{"--data-dir", dir, "ctl", "agents", "show", "9"}, modules.ExitArgument, "HTTP 404: agent not found <9>"},
	} {
		out, plain, code := runMain(t, tc.args...)
		message, ok := strings.CutPrefix(strings.TrimSuffix(plain, "\n"), "Error: ")
		if !ok || code != tc.code || out != "" || (tc.message != "" && message != tc.message) {
			t.Fatalf("%q: exit %d\n%s%s", tc.args, code, out, plain)
		}
		args := append(append([]string{}, tc.args...), "--json")
		out, errOut, code := runMain(t, args...)
		var got map[string]string
		if code != tc.code || out != "" || strings.Count(errOut, "\n") != 1 || !strings.HasSuffix(errOut, "\n") ||
			json.Unmarshal([]byte(errOut), &got) != nil || len(got) != 1 || got["error"] != message {
			t.Errorf("%q: exit %d\nstdout %q\nstderr %q, want the message %q", args, code, out, errOut, message)
		}
		if strings.Contains(errOut, "\\u003c") {
			t.Errorf("%q: < > & are escaped: %q", args, errOut)
		}
	}
	_, errOut, code := runMain(t, "--data-dir", dir, "ctl", "tokens", "revoke", "1", "--json")
	if code != modules.ExitArgument || errOut != "mimamori: error: unknown flag --json\n" {
		t.Errorf("tokens revoke --json: exit %d %q", code, errOut)
	}
}

// ctl accounts create reads nothing from standard input: it sends a
// generated password and shows the account the central answers with that
// password.
func TestAccountsCreateGeneratesPassword(t *testing.T) {
	account := map[string]any{"id": 2, "email": "a@example.com", "display_name": "A", "role": "viewer", "language": "auto", "disabled": false}
	body, _ := json.Marshal(account)
	f, dir := startFakeCentral(t, http.StatusOK, string(body))
	out, errOut, code := runMainInput(t, "Typed-pass-123\n", "--data-dir", dir, "ctl", "accounts", "create", "a@example.com", "--display-name", "A", "--role", "viewer")
	var sent struct {
		Password string `json:"password"`
	}
	if err := json.Unmarshal(f.lastRequest(), &sent); err != nil {
		t.Fatal(err)
	}
	if code != 0 || errOut != "" || len(sent.Password) != 26 || modules.ValidatePassword(sent.Password) != nil {
		t.Fatalf("exit %d, password %q\n%s%s", code, sent.Password, out, errOut)
	}
	var shown map[string]any
	if err := json.Unmarshal([]byte(out), &shown); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	account["id"] = float64(2)
	account["password"] = sent.Password
	if !equalJSON(shown, account) {
		t.Fatalf("shown %v, want %v", shown, account)
	}
}

// equalJSON reports whether two decoded JSON values are equal.
func equalJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// openPTY returns the two ends of a new pseudo-terminal; the test is skipped
// where none can be opened.
func openPTY(t *testing.T) (master, slave *os.File) {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}
	t.Cleanup(func() { m.Close() })
	var unlock int32
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, m.Fd(), syscall.TIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); e != 0 {
		t.Skipf("pseudo-terminal: %v", e)
	}
	var n uint32
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, m.Fd(), syscall.TIOCGPTN, uintptr(unsafe.Pointer(&n))); e != 0 {
		t.Skipf("pseudo-terminal: %v", e)
	}
	s, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("pseudo-terminal: %v", err)
	}
	return m, s
}

// The prompt for a secret read from a terminal, and the line break after
// the value, are on standard output; standard error stays empty.
func TestSecretPromptOnStandardOutput(t *testing.T) {
	master, slave := openPTY(t)
	cmd := exec.Command(os.Args[0], "--data-dir", t.TempDir(), "central", "config", "set", "smtp.password")
	cmd.Env = append(os.Environ(), runMainEnv+"=1")
	cmd.Stdin = slave
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	slave.Close()
	// What the terminal shows is read and dropped, so that it never fills.
	go func() { _, _ = io.Copy(io.Discard, master) }()
	if _, err := io.WriteString(master, "Smtp-secret-1\n"); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("%v\n%s%s", err, out.String(), errOut.String())
	}
	if !strings.HasPrefix(out.String(), "smtp.password: \nsmtp.password set.") || errOut.String() != "" {
		t.Fatalf("stdout %q, stderr %q", out.String(), errOut.String())
	}
}

// The status commands show the errors of the configuration and of the
// local database on standard error, the other lines on standard output.
func TestStatusErrorsOnStandardError(t *testing.T) {
	modules.MigrationsFS = migrationsFS
	central := t.TempDir()
	db, err := modules.OpenSQLite(filepath.Join(central, modules.CentralDBFileName), modules.SchemaCentral)
	if err != nil {
		t.Fatal(err)
	}
	err = db.Write(func(tx models.Writer) error {
		_, err := tx.Exec(`INSERT INTO settings (key, value) VALUES ('config.retention_days', 'x')`)
		return err
	})
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
	out, errOut, code := runMain(t, "--data-dir", central, "central", "status")
	if code != modules.ExitNotRunning || !strings.HasPrefix(out, "central:         not running\ndata dir:") ||
		strings.Contains(out, "configuration:") || !strings.HasPrefix(errOut, "configuration:   ") || strings.Count(errOut, "\n") != 1 {
		t.Errorf("central status: exit %d\nstdout %q\nstderr %q", code, out, errOut)
	}

	agent := t.TempDir()
	if err := os.Mkdir(filepath.Join(agent, modules.AgentLocalDBFileName), 0o700); err != nil {
		t.Fatal(err)
	}
	out, errOut, code = runMain(t, "--data-dir", agent, "agent", "status")
	if code != modules.ExitNotRunning || out != "agent:           not running\n" || !strings.HasPrefix(errOut, "local database:  ") || strings.Count(errOut, "\n") != 1 {
		t.Errorf("agent status: exit %d\nstdout %q\nstderr %q", code, out, errOut)
	}
}
