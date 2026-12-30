package instance

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	ActionMaintenance   = "instance.maintenance"
	EventMaintenanceOn  = "maintenance.on"
	EventMaintenanceOff = "maintenance.off"
	fieldMaintenance    = "maintenance"
)

var (
	errMaintenanceMode = errs.With(errs.ErrMaintenance, errs.Details{Reason: "changes are refused and timers are paused until a human turns maintenance mode off; reading still works, try again later"})
	errNoInstance      = errs.With(errs.ErrNotFound, errs.Details{Field: "instance", Reason: "this data folder has no instance yet; start it once with jobboard server run"})
)

type Status struct {
	InstanceUID      string    `json:"instance_uid"`
	Name             string    `json:"name"`
	Profile          string    `json:"profile"`
	Maintenance      bool      `json:"maintenance"`
	GitHubConfigured bool      `json:"github_configured"`
	RestoredAt       time.Time `json:"restored_at,omitzero"`
	Epoch            int64     `json:"-"`
}

type Maintenance struct {
	GitHubConfigured func() bool

	store    *store.Store
	pipeline *write.Pipeline
	stepUps  *stepup.Service
}

type maintenanceParams struct {
	On bool `json:"on"`
}

type maintenanceDetails struct {
	OnHost bool `json:"on_host,omitempty"`
}

var errNoLongerSignedIn = errs.With(errs.ErrIdentityNotResolved, errs.Details{Reason: "the caller's account, token or web session stopped being valid while it waited"})

func NewMaintenance(st *store.Store, p *write.Pipeline, stepUps *stepup.Service) *Maintenance {
	return &Maintenance{store: st, pipeline: p, stepUps: stepUps}
}

func CheckWritable(ctx context.Context, q *store.Queries) error {
	on, err := q.InstanceInMaintenance(ctx)
	if err != nil {
		return fmt.Errorf("instance: read maintenance mode: %w", err)
	}
	if on {
		return errMaintenanceMode
	}
	return nil
}

func CheckStillAllowed(ctx context.Context, q *store.Queries, p auth.Principal) error {
	active, err := q.CallerStillSignedIn(ctx, db.CallerStillSignedInParams{AccountID: p.AccountID, TokenID: p.TokenID, SessionID: p.SessionID, Now: time.Now().UnixMilli()})
	if err != nil {
		return fmt.Errorf("instance: check the sign-in of %s: %w", p.Name, err)
	}
	if active == 0 {
		return errNoLongerSignedIn
	}
	return CheckWritable(ctx, q)
}

func (m *Maintenance) CheckWritable(ctx context.Context) error {
	return m.store.ReadTx(ctx, func(q *store.Queries) error { return CheckWritable(ctx, q) })
}

func (m *Maintenance) Status(ctx context.Context) (Status, error) {
	var out Status
	err := m.store.ReadTx(ctx, func(q *store.Queries) error {
		row, err := instanceRow(ctx, q)
		out = statusOf(row)
		return err
	})
	if err != nil {
		return Status{}, err
	}
	return m.withGitHub(out), nil
}

func (m *Maintenance) withGitHub(status Status) Status {
	status.GitHubConfigured = m.GitHubConfigured != nil && m.GitHubConfigured()
	return status
}

func (m *Maintenance) Set(ctx context.Context, a stepup.Actor, on bool) (Status, error) {
	if err := authz.Can(ctx, a.Principal, authz.ChangeInstanceSettings, authz.Target{StepUpConfirmed: true}); err != nil {
		return Status{}, err
	}
	out, err := stepup.Confirm(ctx, m.stepUps, m.pipeline, a, ActionMaintenance, func(ctx context.Context, q *store.Queries) (stepup.Plan[Status], error) {
		row, err := instanceRow(ctx, q)
		if err != nil {
			return stepup.Plan[Status]{}, err
		}
		if statusOf(row).Maintenance == on {
			return stepup.Plan[Status]{}, errs.With(errs.ErrConflict, errs.Details{Field: fieldMaintenance, Reason: "maintenance mode is already " + onOff(on)})
		}
		return stepup.Plan[Status]{
			Params:      maintenanceParams{On: on},
			Description: describeMaintenance(on),
			Apply: func(w *write.W) (Status, error) {
				return m.apply(w, row, on, a.Principal, a.SourceIP)
			},
		}, nil
	})
	if err != nil {
		return Status{}, err
	}
	return m.withGitHub(out), nil
}

func (m *Maintenance) SetOnHost(ctx context.Context, on bool) (changed bool, err error) {
	_, err = m.pipeline.Do(ctx, write.Meta{Interface: write.InterfaceCLI}, func(w *write.W) (write.Result, error) {
		row, err := instanceRow(w.Context(), w.Queries())
		if err != nil || statusOf(row).Maintenance == on {
			return write.Result{}, err
		}
		changed = true
		_, err = m.apply(w, row, on, auth.Principal{}, "")
		return write.Result{}, err
	})
	return changed && err == nil, err
}

func (m *Maintenance) apply(w *write.W, row db.Instance, on bool, by auth.Principal, sourceIP string) (Status, error) {
	ctx, q := w.Context(), w.Queries()
	before := statusOf(row).Maintenance
	row.Maintenance = 1
	if !on {
		grace, err := graceSetting(ctx, q)
		if err != nil {
			return Status{}, err
		}
		row.Maintenance = 0
		row.GraceUntilItime = row.ClockItime + grace
	}
	if err := q.SetInstanceMaintenance(ctx, db.SetInstanceMaintenanceParams{Maintenance: row.Maintenance, GraceUntilItime: row.GraceUntilItime}); err != nil {
		return Status{}, fmt.Errorf("instance: set maintenance: %w", err)
	}
	if err := w.Activity(write.ActivityEntry{Action: ActionMaintenance, Field: fieldMaintenance, OldValue: before, NewValue: on}); err != nil {
		return Status{}, err
	}
	return statusOf(row), m.record(w, on, by, sourceIP)
}

func (m *Maintenance) record(w *write.W, on bool, by auth.Principal, sourceIP string) error {
	details, err := json.Marshal(maintenanceDetails{OnHost: by.AccountID == 0})
	if err != nil {
		return fmt.Errorf("instance: maintenance event details: %w", err)
	}
	event := EventMaintenanceOff
	if on {
		event = EventMaintenanceOn
	}
	ctx, meta := w.Context(), w.Meta()
	return m.store.SecurityWrite(ctx, func(sec *store.Security) error {
		return sec.AppendEvent(ctx, store.SecurityEvent{
			At:          w.Now(),
			Event:       event,
			AccountID:   meta.ActorID,
			AccountName: by.Name,
			TokenID:     meta.TokenID,
			SessionID:   meta.SessionID,
			Interface:   string(meta.Interface),
			SourceIP:    sourceIP,
			Details:     details,
		})
	})
}

func instanceRow(ctx context.Context, q *store.Queries) (db.Instance, error) {
	row, err := q.GetInstance(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return db.Instance{}, errNoInstance
	}
	if err != nil {
		return db.Instance{}, fmt.Errorf("instance: read row: %w", err)
	}
	return row, nil
}

func statusOf(row db.Instance) Status {
	status := Status{InstanceUID: row.InstanceUid, Name: row.Name, Profile: row.Profile, Maintenance: row.Maintenance == 1, Epoch: row.Epoch}
	if row.RestoredAt.Valid {
		status.RestoredAt = time.UnixMilli(row.RestoredAt.Int64).UTC()
	}
	return status
}

func graceSetting(ctx context.Context, q *store.Queries) (int64, error) {
	value, err := settings.Resolve(ctx, q, 0, settings.GracePeriod)
	if err != nil {
		return 0, err
	}
	ms, ok := value.(int64)
	if !ok {
		return 0, fmt.Errorf("instance: %s holds %T, not a number", settings.GracePeriod, value)
	}
	return ms, nil
}

func describeMaintenance(on bool) string {
	if on {
		return "Turn maintenance mode on: the instance refuses changes and pauses all timers until it is turned off"
	}
	return "Turn maintenance mode off: the instance accepts changes again and timers continue after a grace period"
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}
