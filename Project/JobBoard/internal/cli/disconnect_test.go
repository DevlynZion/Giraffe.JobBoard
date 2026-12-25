package cli

import (
	"errors"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
)

const (
	agentsCutOff  = "Agents on this machine cannot use the instance until it is connected again\n"
	notRevoked    = "warning: the stored sign-in was deleted here but not revoked; it stays valid on the instance until it is revoked or expires\n"
	stillSignedIn = "error: you are still signed in to \"Home\": run jobboard logout --instance \"Home\" first, or pass --force to delete the sign-in here without revoking it\n"
)

func (c *testCLI) wantAddresses(want ...string) {
	c.t.Helper()
	var got []string
	for _, i := range c.known() {
		got = append(got, i.Address)
	}
	if !slices.Equal(got, want) {
		c.t.Errorf("saved addresses %q, want %q", got, want)
	}
}

func TestDisconnectByNameOrAddress(t *testing.T) {
	for _, target := range []string{"Home", "http://localhost:1", " HTTP://LocalHost:1/ "} {
		c := newTestCLI(t)
		c.connect("http://localhost:2", "u2", "Work")
		c.connect("http://localhost:1", "u1", "Home")
		c.want([]string{"disconnect", target}, 0, "Disconnected from Home at http://localhost:1 (ID u1)\n"+agentsCutOff, "")
		c.wantAddresses("http://localhost:2")
	}
}

func TestDisconnectInJSON(t *testing.T) {
	c := newTestCLI(t)
	c.connect("http://localhost:1", "u1", "Home")
	c.want([]string{"disconnect", "Home", "--json"}, 0,
		`{"contract":"1","ok":true,"data":{"instance":"Home","instance_uid":"u1","address":"http://localhost:1"}}`+"\n", "")
	c.wantAddresses()
}

func TestDisconnectSendsNoRequest(t *testing.T) {
	c, s := newSignInCLI(t)
	c.connect(s.url, "u1", "Home")
	c.store(credstore.HumanKey("u1"), storedHuman)
	c.want([]string{"disconnect", "Home"}, 5, "", stillSignedIn)
	c.want([]string{"disconnect", s.url, "--force"}, 0, "Disconnected from Home at "+s.url+" (ID u1)\n"+agentsCutOff, notRevoked)
	s.wantRequests(t)
}

func TestDisconnectRefusals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		args   []string
		code   int
		stderr string
	}{
		{"another case", []string{"home"}, 2, "error: no saved instance is named \"home\"\n"},
		{"an address without a scheme is a name", []string{"localhost:1"}, 2, "error: no saved instance is named \"localhost:1\"\n"},
		{"unknown address", []string{"http://localhost:3/"}, 2, "error: no instance is saved at http://localhost:3\n"},
		{"bad address", []string{"ftp://localhost"}, 13, "error: invalid input: field address; must be an http or https address such as http://localhost:7744\n"},
		{"ambiguous name", []string{"Home"}, 13, "error: several saved instances are named \"Home\"; pass the address of one: http://localhost:2, http://localhost:1\n"},
		{"ambiguous name with --force", []string{"Home", "--force"}, 13, "error: several saved instances are named \"Home\"; pass the address of one: http://localhost:2, http://localhost:1\n"},
		{"--instance", []string{"http://localhost:1", "--instance", "Home"}, 13, "error: leave out --instance: " + namedByArgument + "\n"},
		{"--board", []string{"http://localhost:1", "--board", "GJ"}, 13, "error: leave out --board: " + namedByArgument + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestCLI(t)
			c.connect("http://localhost:1", "u1", "Home")
			c.connect("http://localhost:2", "u2", "Home")
			c.want(append([]string{"disconnect"}, tc.args...), tc.code, "", tc.stderr)
			c.wantAddresses("http://localhost:2", "http://localhost:1")
		})
	}
}

func TestDisconnectFromTheLastAddressWhileSignedIn(t *testing.T) {
	c := newTestCLI(t)
	c.connect("http://localhost:1", "u1", "Home")
	c.store(credstore.HumanKey("u1"), storedHuman)
	c.store(credstore.HumanKey("u2"), "other")
	c.store(credstore.EnrollKey("u1", "GJ"), "enroll")
	c.store(credstore.WorktreeKey("w1"), "agent")
	c.want([]string{"disconnect", "Home"}, 5, "", stillSignedIn)
	c.wantAddresses("http://localhost:1")
	if c.humanToken() != storedHuman {
		t.Error("the refused command deleted the token")
	}
	c.want([]string{"disconnect", "Home", "--force", "--quiet"}, 0, "Disconnected from Home at http://localhost:1 (ID u1)\n"+agentsCutOff, notRevoked)
	c.wantAddresses()
	if c.humanToken() != "" {
		t.Error("the token is still stored")
	}
	for key, want := range map[string]string{
		credstore.HumanKey("u2"):        "other",
		credstore.EnrollKey("u1", "GJ"): "enroll",
		credstore.WorktreeKey("w1"):     "agent",
	} {
		if got, err := c.creds.Get(credstore.Service, key); err != nil || got != want {
			t.Errorf("%s = %q, %v; want it untouched", key, got, err)
		}
	}
}

func TestDisconnectFromOneOfTwoAddressesKeepsTheSignIn(t *testing.T) {
	for _, flags := range [][]string{nil, {"--force"}} {
		c, s := newSignInCLI(t)
		gone := httptest.NewServer(nil)
		gone.Close()
		c.connect(s.url, "u1", "Home")
		c.connect(gone.URL, "u1", "Home")
		c.store(credstore.HumanKey("u1"), storedHuman)
		c.want(append([]string{"disconnect", gone.URL}, flags...), 0,
			"Disconnected from Home at "+gone.URL+" (ID u1)\nThe instance is still connected at "+s.url+"\n", "")
		c.wantAddresses(s.url)
		if c.humanToken() != storedHuman {
			t.Error("the token was deleted")
		}
		c.terminal = true
		if code, stdout, stderr := c.run("whoami"); code != 0 || !strings.HasPrefix(stdout, "alice (human)\n") {
			t.Errorf("whoami at the other address: %d, %q, %q", code, stdout, stderr)
		}
	}
}

func TestDisconnectSaysHowToSignOutWhenInstancesShareAName(t *testing.T) {
	c, s := newSignInCLI(t)
	c.connect("http://localhost:1", "u1", "Home")
	c.connect(s.url, "u1", "Home")
	c.connect("http://localhost:2", "u2", "Home")
	c.store(credstore.HumanKey("u1"), storedHuman)
	c.store(credstore.HumanKey("u2"), "other")
	c.want([]string{"disconnect", "http://localhost:1"}, 0,
		"Disconnected from Home at http://localhost:1 (ID u1)\nThe instance is still connected at "+s.url+"\n", "")
	c.want([]string{"disconnect", s.url}, 5, "", "error: you are still signed in to \"Home\": another saved instance has the same name, so run jobboard connect "+s.url+
		" --name <new-name> and then jobboard logout --instance <new-name> first,"+
		" or pass --force to delete the sign-in here without revoking it\n")
	c.wantAddresses("http://localhost:2", s.url)
	s.wantRequests(t)

	c.want([]string{"connect", s.url, "--name", "Old", "--yes"}, 0, "Connected to Old at "+s.url+" (its own name is Home, ID u1)\n", "")
	c.want([]string{"logout", "--instance", "Old"}, 0, "Signed out of Old\nas alice\n", "")
	s.wantRequests(t, "GET instance", "GET whoami", "DELETE tokens/7")
	c.want([]string{"disconnect", s.url}, 0, "Disconnected from Old at "+s.url+" (ID u1)\n"+agentsCutOff, "")
	c.wantAddresses("http://localhost:2")
	if got, err := c.creds.Get(credstore.Service, credstore.HumanKey("u2")); err != nil || got != "other" {
		t.Errorf("the other instance's sign-in = %q, %v; want it untouched", got, err)
	}
}

type brokenCreds struct {
	*credstore.Memory
	getErr, deleteErr error
}

func (b brokenCreds) Get(service, key string) (string, error) {
	if b.getErr != nil {
		return "", b.getErr
	}
	return b.Memory.Get(service, key)
}

func (b brokenCreds) Delete(string, string) error {
	return b.deleteErr
}

func TestDisconnectKeepsTheEntryWhenTheSignInCannotBeDeleted(t *testing.T) {
	broken := errors.New("broken")
	for name, tc := range map[string]struct {
		creds  brokenCreds
		stderr string
	}{
		"read":   {brokenCreds{getErr: broken}, "error: identity not resolved: the credential store cannot be read: broken\n"},
		"delete": {brokenCreds{deleteErr: broken}, "error: identity not resolved: the token cannot be deleted from the credential store: broken\n"},
	} {
		t.Run(name, func(t *testing.T) {
			c := newTestCLI(t)
			c.connect("http://localhost:1", "u1", "Home")
			c.store(credstore.HumanKey("u1"), storedHuman)
			tc.creds.Memory = c.creds
			a, run := c.app("disconnect", "Home", "--force")
			a.openCreds = func() (credstore.Store, error) { return tc.creds, nil }
			if code, stdout, stderr := run(); code != 8 || stdout != "" || stderr != tc.stderr {
				t.Errorf("%d, %q, %q", code, stdout, stderr)
			}
			c.wantAddresses("http://localhost:1")
		})
	}
}

func TestDisconnectShowsNoControlCharacters(t *testing.T) {
	c := newTestCLI(t)
	const saved = `{"format":1,"instances":[{"address":"http://localhost:1","instance_uid":"u1\nx","name":"Ho\u001b[2J\nme"}]}`
	if err := os.WriteFile(client.NewInstanceStore(c.home).Path(), []byte(saved), 0o600); err != nil {
		t.Fatal(err)
	}
	c.want([]string{"disconnect", "http://localhost:1"}, 0, "Disconnected from Ho me at http://localhost:1 (ID u1 x)\n"+agentsCutOff, "")
}

func TestDisconnectWithNothingSaved(t *testing.T) {
	newTestCLI(t).want([]string{"disconnect", "Home"}, 2, "", "error: no saved instance is named \"Home\"\n")
}
