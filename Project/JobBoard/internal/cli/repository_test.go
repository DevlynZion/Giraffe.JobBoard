package cli

import (
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/repoinit"
)

func TestRepositoryReadsTheInstalledConfiguration(t *testing.T) {
	c := newTestCLI(t)
	c.write(".jobboard/config.json", `{}`)
	a := c.parsed()
	dir, err := a.workDir()
	if err != nil {
		t.Fatal(err)
	}
	root, ok := repositoryRoot(dir)
	if !ok {
		t.Fatal("the test folder is not a repository")
	}
	plan, err := repoinit.PlanInstall(root, nil, repoinit.Config{
		Board: "GJ", Instance: "Home", InstanceUID: "u1", Address: "http://localhost:7744", IntegrationVersion: "1.0.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.Apply(repoinit.ConfigPath); err != nil {
		t.Fatal(err)
	}
	got, err := a.repository()
	if want := (repository{Board: "GJ", Instance: "Home", InstanceUID: "u1", Address: "http://localhost:7744"}); got != want || err != nil {
		t.Errorf("repository = %+v, %v; want %+v", got, err, want)
	}
}
