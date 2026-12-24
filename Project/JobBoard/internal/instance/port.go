package instance

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"strconv"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
)

const portAnswerWait = time.Second

func PortTakenByOther(ctx context.Context, dataDir string) (port int, taken bool) {
	if used, err := InUse(dataDir); err != nil || used {
		return 0, false
	}
	listen := Listen{Host: DefaultHost, Port: DefaultPort}
	file, found, err := ReadFile(dataDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, false
	}
	if found {
		listen = file.Listen
	}
	hosts, err := api.LoopbackHosts(listen.Host)
	if err != nil || listen.Port <= 0 {
		return 0, false
	}
	dialer := net.Dialer{Timeout: portAnswerWait}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(hosts[0], strconv.Itoa(listen.Port)))
	if err != nil {
		return 0, false
	}
	_ = conn.Close()
	return listen.Port, true
}
