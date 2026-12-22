package instance

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/recovery"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func IssueRecoveryCode(ctx context.Context, dataDir, account, appVersion string) (issued recovery.Issued, err error) {
	if strings.TrimSpace(dataDir) == "" {
		return recovery.Issued{}, ErrNoDataDir
	}
	st, err := store.Open(ctx, dataDir, store.Options{AppVersion: appVersion, ExistingOnly: true})
	if err != nil {
		return recovery.Issued{}, fmt.Errorf("instance: open data folder %q: %w", dataDir, err)
	}
	defer func() {
		if cerr := st.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("instance: close stores: %w", cerr)
		}
	}()
	file, found, err := ReadFile(dataDir)
	if err != nil {
		return recovery.Issued{}, err
	}
	port := file.Listen.Port
	if !found || port == 0 {
		port = DefaultPort
	}
	recoveries := recovery.New(st, write.New(st, time.Now), nil)
	recoveries.BaseURL = passkey.LocalOrigin(port)
	return recoveries.IssueOnHost(ctx, account)
}
