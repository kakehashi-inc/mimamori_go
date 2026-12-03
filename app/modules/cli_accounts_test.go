package modules

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alecthomas/kong"

	"mimamori/app/models"
)

// The account commands take the e-mail address and the display name.
func TestAccountCommandArguments(t *testing.T) {
	var cli struct {
		Ctl     CtlCmd     `cmd:""`
		Central CentralCmd `cmd:""`
	}
	parser, err := kong.New(&cli, kong.Vars(CLIVars()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parser.Parse([]string{"ctl", "accounts", "create", "a@example.com", "--display-name", "Alice", "--role", "viewer"}); err != nil {
		t.Fatal(err)
	}
	if c := cli.Ctl.Accounts.Create; c.Email != "a@example.com" || c.DisplayName != "Alice" || c.Role != "viewer" || c.Language != "auto" {
		t.Errorf("create: %+v", c)
	}
	if _, err := parser.Parse([]string{"ctl", "accounts", "email", "3", "b@example.com"}); err != nil {
		t.Fatal(err)
	}
	if c := cli.Ctl.Accounts.Email; c.ID != 3 || c.Email != "b@example.com" {
		t.Errorf("email: %+v", c)
	}
	if _, err := parser.Parse([]string{"ctl", "accounts", "display-name", "3", "Bob B"}); err != nil {
		t.Fatal(err)
	}
	if c := cli.Ctl.Accounts.DisplayName; c.ID != 3 || c.Name != "Bob B" {
		t.Errorf("display-name: %+v", c)
	}
	for _, v := range []string{"on", "off"} {
		ctx, err := parser.Parse([]string{"ctl", "accounts", "notify", "4", v})
		if err != nil {
			t.Fatal(err)
		}
		if c := cli.Ctl.Accounts.Notify; ctx.Command() != "ctl accounts notify <id> <state>" || c.ID != 4 || c.State != v {
			t.Errorf("notify %s: %q %+v", v, ctx.Command(), c)
		}
	}
	for _, args := range [][]string{{"ctl", "accounts", "notify", "4", "yes"}, {"ctl", "accounts", "notify", "4"}} {
		if _, err := parser.Parse(args); err == nil {
			t.Errorf("%v must be rejected", args)
		}
	}
	if _, err := parser.Parse([]string{"central", "init-admin", "--email", "root@localhost", "--display-name", "Root"}); err != nil {
		t.Fatal(err)
	}
	if c := cli.Central.InitAdmin; c.Email != "root@localhost" || c.DisplayName != "Root" || c.Language != "auto" {
		t.Errorf("init-admin: %+v", c)
	}
	if _, err := parser.Parse([]string{"central", "reset-password", "--email", "root@localhost"}); err != nil {
		t.Fatal(err)
	}
	if cli.Central.ResetPassword.Email != "root@localhost" {
		t.Errorf("reset-password: %+v", cli.Central.ResetPassword)
	}
	if _, err := parser.Parse([]string{"central", "reset-password", "--name", "root"}); err == nil {
		t.Error("reset-password --name must be gone")
	}
	// The display name is required (checked with a fresh parser each time).
	for _, args := range [][]string{
		{"ctl", "accounts", "create", "a@example.com", "--role", "viewer"},
		{"central", "init-admin", "--email", "root@localhost"},
	} {
		var fresh struct {
			Ctl     CtlCmd     `cmd:""`
			Central CentralCmd `cmd:""`
		}
		p, err := kong.New(&fresh, kong.Vars(CLIVars()))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Parse(args); err == nil {
			t.Errorf("%v: --display-name must be required", args)
		}
	}
}

// central init-admin reads nothing from standard input: it makes the
// password, stores its hash and prints it on the line after the one that
// names the administrator.
func TestInitAdminGeneratesPassword(t *testing.T) {
	MigrationsFS = os.DirFS("../..")
	dir := t.TempDir()
	prevDir := dataDirOverride
	SetDataDir(dir)
	prevStdin := stdin
	t.Cleanup(func() { SetDataDir(prevDir); stdin = prevStdin })
	stdin = bufio.NewReader(strings.NewReader("Typed-pass-123\n"))

	out, err := workersOutput(t, (&CentralInitAdminCmd{Email: "root@example.com", DisplayName: "Root", Language: "auto"}).Run)
	if err != nil {
		t.Fatal(err)
	}
	head, pw, _ := strings.Cut(out, "Password: ")
	pw, end := strings.CutSuffix(pw, "\n")
	if head != "Administrator \"root@example.com\" created.\n" || !end || len(pw) != 26 || ValidatePassword(pw) != nil {
		t.Fatalf("output %q", out)
	}
	if rest, _ := stdin.ReadString('\n'); rest != "Typed-pass-123\n" {
		t.Fatalf("standard input was read: %q left", rest)
	}
	db, err := OpenSQLite(filepath.Join(dir, CentralDBFileName), SchemaCentral)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a, err := models.GetAccountByEmail(db.Read(), "root@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if a.Role != models.RoleAdmin || !VerifyPassword(a.PasswordHash, pw) {
		t.Fatalf("the stored administrator does not have the printed password: %+v", a)
	}
}
