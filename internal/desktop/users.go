package desktop

import (
	"fmt"
	"strings"
	"time"

	"github.com/lawless0910/LawOps/internal/sysinfo"
)

// The users and SSH keys tool, on the root shell like the services tool.
// Every change reads the accounts again first and builds its script from
// what the server has now, so the protections (root, the login user, its
// last key, system accounts) hold against the current state.

func (t *tab) usersRead() (sysinfo.Users, error) {
	out, err := t.svcRun(time.Minute, sysinfo.UsersScript)
	if err != nil {
		return sysinfo.Users{}, err
	}
	return sysinfo.ParseUsers(out)
}

// UsersOpen opens the tool: sudo (asking for the password if it wants
// one), then the accounts.
func (m *Manager) UsersOpen(id string) (sysinfo.Users, error) {
	t, err := m.get(id)
	if err != nil {
		return sysinfo.Users{}, err
	}
	t.toolOpen("users")
	return t.usersRead()
}

// UserChange is one change to an account. Password is used once, for
// chpasswd's input, and kept nowhere.
type UserChange struct {
	Action     string          `json:"action"` // addkey, rmkey, create, password, lock, unlock, sudo, delete
	User       string          `json:"user"`
	Key        string          `json:"key,omitempty"`  // addkey: the public key
	Blob       string          `json:"blob,omitempty"` // rmkey: which key
	New        sysinfo.NewUser `json:"new,omitempty"`  // create
	Password   string          `json:"password,omitempty"`
	Expire     bool            `json:"expire,omitempty"` // password: change at next login
	On         bool            `json:"on,omitempty"`     // sudo
	Confirm    string          `json:"confirm,omitempty"`
	RemoveHome bool            `json:"remove_home,omitempty"`
}

// UserResult is how a change went, and the accounts after it.
type UserResult struct {
	OK     bool          `json:"ok"`
	Output string        `json:"output"`
	State  sysinfo.Users `json:"state"`
}

// UsersAction makes change c, then reads the accounts again.
func (m *Manager) UsersAction(id string, c UserChange) (UserResult, error) {
	t, err := m.get(id)
	if err != nil {
		return UserResult{}, err
	}
	us, err := t.usersRead()
	if err != nil {
		return UserResult{}, err
	}
	var script string
	switch c.Action {
	case "addkey":
		script, err = us.AddKeyScript(c.User, c.Key)
	case "rmkey":
		script, err = us.RemoveKeyScript(c.User, c.Blob)
	case "create":
		c.New.Name = strings.TrimSpace(c.New.Name)
		c.New.Gecos = strings.TrimSpace(c.New.Gecos)
		script, err = us.CreateUserScript(c.New)
		if err == nil && c.Password != "" {
			// The account does not exist yet for the password script's
			// checks: it is set in a second step below.
			err = sysinfo.CheckPassword(c.Password)
		}
	case "password":
		script, err = us.SetPasswordScript(c.User, c.Password, c.Expire)
	case "lock":
		script, err = us.LockScript(c.User)
	case "unlock":
		script, err = us.UnlockScript(c.User)
	case "sudo":
		script, err = us.SudoScript(c.User, c.On)
	case "delete":
		script, err = us.DeleteUserScript(c.User, c.Confirm, c.RemoveHome)
	default:
		err = fmt.Errorf("không rõ thao tác %q", c.Action)
	}
	if err != nil {
		return UserResult{}, err
	}
	res := t.usersRun(script)
	if res.OK && c.Action == "create" && c.Password != "" {
		if after, err := t.usersRead(); err == nil {
			if s, err := after.SetPasswordScript(c.New.Name, c.Password, c.Expire); err == nil {
				r := t.usersRun(s)
				res.OK = r.OK
				res.Output = strings.TrimSpace(res.Output + "\n" + r.Output)
			}
		}
	}
	if s, err := t.usersRead(); err == nil {
		res.State = s
	} else {
		res.State = us
	}
	return res, nil
}

// usersRun runs an action script in a subshell (they exit on failure)
// and says whether it ended well.
func (t *tab) usersRun(script string) UserResult {
	out, err := t.svcRun(2*time.Minute, "(\n"+script+"\n)\necho; echo @@rc $?")
	if err != nil {
		return UserResult{Output: err.Error()}
	}
	res := UserResult{}
	if i := strings.LastIndex(out, "@@rc "); i >= 0 {
		res.OK = strings.TrimSpace(out[i+5:]) == "0"
		out = out[:i]
	}
	res.Output = strings.TrimSpace(out)
	return res
}

// UsersClose closes the tool's root shell.
func (m *Manager) UsersClose(id string) { m.toolClose(id, "users") }
