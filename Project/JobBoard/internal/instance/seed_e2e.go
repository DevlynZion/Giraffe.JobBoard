//go:build e2e

package instance

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/account"
	instancesvc "github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func SeedSession(ctx context.Context, dataDir, name, appVersion string) (created session.Created, err error) {
	dataDir, err = existingDataDir(dataDir)
	if err != nil {
		return session.Created{}, err
	}
	st, err := store.Open(ctx, dataDir, store.Options{AppVersion: appVersion, ExistingOnly: true})
	if err != nil {
		return session.Created{}, fmt.Errorf("instance: open data folder %q: %w", dataDir, err)
	}
	defer func() { err = errors.Join(err, st.Close()) }()
	human, err := account.New(st, write.New(st, time.Now), time.Now).CreateHuman(ctx, name, "", 0)
	if err != nil {
		return session.Created{}, err
	}
	return session.NewService(st, instancesvc.New(st).NowITime).Create(ctx, human.ID, session.Client{UserAgent: "e2e"})
}
