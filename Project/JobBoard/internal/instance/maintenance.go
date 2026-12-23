package instance

import (
	"context"
	"fmt"
	"strings"
	"time"

	instancesvc "github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func SetMaintenance(ctx context.Context, dataDir string, on bool, appVersion string) (changed bool, err error) {
	if strings.TrimSpace(dataDir) == "" {
		return false, ErrNoDataDir
	}
	st, err := store.Open(ctx, dataDir, store.Options{AppVersion: appVersion, ExistingOnly: true})
	if err != nil {
		return false, fmt.Errorf("instance: open data folder %q: %w", dataDir, err)
	}
	defer func() {
		if cerr := st.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("instance: close stores: %w", cerr)
		}
	}()
	return instancesvc.NewMaintenance(st, write.New(st, time.Now), nil).SetOnHost(ctx, on)
}
