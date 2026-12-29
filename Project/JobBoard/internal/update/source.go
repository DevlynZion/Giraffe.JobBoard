package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/release"
)

const (
	defaultBaseURL = "https://api.github.com"
	latestPath     = "/repos/DevlynZion/Giraffe.JobBoard/releases/latest"
	userAgent      = "jobboard"

	sumsName      = "SHA256SUMS"
	signatureName = "SHA256SUMS.sig"

	maxAnswer    = 4 << 20
	maxSums      = 1 << 20
	maxSignature = 4 << 10
	maxArchive   = 256 << 20
	maxRedirects = 10
)

var (
	ErrNoRelease = errors.New("no published release was found")

	errNotFound = errors.New("the file was not found")
)

type Source struct {
	BaseURL   string
	HTTP      *http.Client
	PublicKey []byte
	OS        string
	Arch      string
}

type Release struct {
	Version Version

	files map[string]string
}

func NewSource() *Source {
	return &Source{
		BaseURL:   defaultBaseURL,
		HTTP:      &http.Client{CheckRedirect: checkRedirect},
		PublicKey: release.PublicKey,
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
	}
}

func (s *Source) Latest(ctx context.Context) (Release, error) {
	body, err := s.get(ctx, s.BaseURL+latestPath, "application/vnd.github+json", maxAnswer)
	if errors.Is(err, errNotFound) {
		return Release{}, ErrNoRelease
	}
	if err != nil {
		return Release{}, err
	}
	var answer struct {
		Tag    string `json:"tag_name"`
		Assets []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return Release{}, fmt.Errorf("read the latest release: %w", err)
	}
	version, ok := ParseVersion(answer.Tag)
	if !ok {
		return Release{}, fmt.Errorf("the latest release has the tag %q, which is not a version", answer.Tag)
	}
	found := Release{Version: version, files: map[string]string{}}
	for _, asset := range answer.Assets {
		found.files[asset.Name] = asset.URL
	}
	return found, nil
}

func (s *Source) Download(ctx context.Context, wanted Release) ([]byte, error) {
	sums, err := s.file(ctx, wanted, sumsName, maxSums)
	if err != nil {
		return nil, err
	}
	signature, err := s.file(ctx, wanted, signatureName, maxSignature)
	if err != nil {
		return nil, err
	}
	if err := checkSignature(s.PublicKey, sums, signature); err != nil {
		return nil, err
	}
	name := s.archiveName(wanted.Version)
	sum, err := checksumOf(sums, name)
	if err != nil {
		return nil, err
	}
	archive, err := s.file(ctx, wanted, name, maxArchive)
	if err != nil {
		return nil, err
	}
	if err := checkSum(name, archive, sum); err != nil {
		return nil, err
	}
	return s.programIn(name, archive)
}

func (s *Source) file(ctx context.Context, wanted Release, name string, limit int64) ([]byte, error) {
	address, ok := wanted.files[name]
	if !ok {
		return nil, fmt.Errorf("release %s has no file %s", wanted.Version, name)
	}
	body, err := s.get(ctx, address, "application/octet-stream", limit)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", name, err)
	}
	return body, nil
}

func (s *Source) get(ctx context.Context, address, accept string, limit int64) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	base, err := url.Parse(s.BaseURL)
	if err != nil {
		return nil, err
	}
	if err := staysEncrypted(base, request.URL); err != nil {
		return nil, err
	}
	request.Header.Set("Accept", accept)
	request.Header.Set("User-Agent", userAgent)
	response, err := s.HTTP.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, errNotFound
	default:
		return nil, fmt.Errorf("%s answered %s", request.URL.Host, response.Status)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("the answer is larger than %d bytes", limit)
	}
	return body, nil
}

func checkRedirect(next *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return errors.New("too many redirects")
	}
	return staysEncrypted(via[0].URL, next.URL)
}

func staysEncrypted(from, to *url.URL) error {
	if from.Scheme == "https" && to.Scheme != "https" {
		return fmt.Errorf("the address on %s does not use https", to.Host)
	}
	return nil
}
