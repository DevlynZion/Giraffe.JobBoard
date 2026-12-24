package repoinit

import "github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"

type IntegrationState string

const (
	IntegrationAbsent   IntegrationState = "absent"
	IntegrationCurrent  IntegrationState = "current"
	IntegrationMissing  IntegrationState = "missing files"
	IntegrationChanged  IntegrationState = "changed files"
	IntegrationOutdated IntegrationState = "outdated"
	IntegrationNewer    IntegrationState = "newer"
)

type Integration struct {
	State   IntegrationState
	Version string
	Paths   []string
	Upgrade Plan
}

func CheckIntegration(dir string, templates []Template, version string) (Integration, error) {
	config, found, err := ReadConfig(dir)
	if err != nil {
		return Integration{}, err
	}
	if !found {
		return Integration{State: IntegrationAbsent}, nil
	}
	result := Integration{State: IntegrationCurrent, Version: config.IntegrationVersion}
	if client.Older(version, config.IntegrationVersion) {
		result.State = IntegrationNewer
		return result, nil
	}
	config.IntegrationVersion = version
	result.Upgrade, err = PlanInstall(dir, templates, config)
	if err != nil {
		return Integration{}, err
	}
	var missing, changed []string
	for _, op := range result.Upgrade.Operations {
		if op.lacksContent() {
			missing = append(missing, op.Path)
		} else {
			changed = append(changed, op.Path)
		}
	}
	switch {
	case result.Version != version:
		result.State = IntegrationOutdated
	case len(missing) > 0:
		result.State, result.Paths = IntegrationMissing, missing
	case len(changed) > 0:
		result.State, result.Paths = IntegrationChanged, changed
	}
	return result, nil
}

func (op Operation) lacksContent() bool {
	if op.Action == ActionUpsertSection {
		_, found, err := findSection(op.Path, string(op.before.content))
		return err == nil && !found
	}
	return op.Action == ActionCreate
}
