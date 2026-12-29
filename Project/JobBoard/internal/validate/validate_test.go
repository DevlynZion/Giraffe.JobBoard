package validate

import (
	"errors"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

func expect(t *testing.T, err error, want *errs.Error, field string) {
	t.Helper()
	if want == nil {
		if err != nil {
			t.Fatalf("want no error, got %v", err)
		}
		return
	}
	if !errors.Is(err, want) {
		t.Fatalf("want %v, got %v", want, err)
	}
	details, ok := errs.DetailsOf(err)
	if !ok {
		t.Fatalf("error %v carries no details", err)
	}
	if details.Field != field {
		t.Fatalf("want field %q, got %q", field, details.Field)
	}
	if details.Reason == "" {
		t.Fatalf("error %v carries no reason", err)
	}
}

func TestBranchName(t *testing.T) {
	cases := []struct {
		name string
		want *errs.Error
	}{
		{"feat/gj-42-login", nil},
		{"epic/login-revamp", nil},
		{"main", nil},
		{"fix/9-a.b", nil},
		{"foo./bar", nil},
		{"a@b", nil},
		{"rel/v1.2", nil},
		{"feature/übersetzung", nil},
		{"x-", nil},
		{"-x", errs.ErrInvalidInput},
		{"a..b", errs.ErrInvalidInput},
		{"a.lock", errs.ErrInvalidInput},
		{"a.lock/b", errs.ErrInvalidInput},
		{"a b", errs.ErrInvalidInput},
		{"@", errs.ErrInvalidInput},
		{"HEAD", errs.ErrInvalidInput},
		{"", errs.ErrInvalidInput},
		{"a/", errs.ErrInvalidInput},
		{"/a", errs.ErrInvalidInput},
		{"a//b", errs.ErrInvalidInput},
		{"a.", errs.ErrInvalidInput},
		{".a", errs.ErrInvalidInput},
		{"a/.b", errs.ErrInvalidInput},
		{"a@{b", errs.ErrInvalidInput},
		{"a~b", errs.ErrInvalidInput},
		{"a^b", errs.ErrInvalidInput},
		{"a:b", errs.ErrInvalidInput},
		{"a?b", errs.ErrInvalidInput},
		{"a*b", errs.ErrInvalidInput},
		{"a[b", errs.ErrInvalidInput},
		{`a\b`, errs.ErrInvalidInput},
		{"a\tb", errs.ErrInvalidInput},
		{"a\x00b", errs.ErrInvalidInput},
		{"a\x7fb", errs.ErrInvalidInput},
		{"a\xffb", errs.ErrInvalidInput},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			expect(t, BranchName("branch", c.name), c.want, "branch")
		})
	}
}

func TestBranchNameUsesTheGivenField(t *testing.T) {
	expect(t, BranchName("base_branch", "-x"), errs.ErrInvalidInput, "base_branch")
}

func TestBranchNameLength(t *testing.T) {
	expect(t, BranchName("branch", strings.Repeat("a", MaxBranchNameBytes)), nil, "")
	expect(t, BranchName("branch", strings.Repeat("a", MaxBranchNameBytes+1)), errs.ErrTooLarge, "branch")
	expect(t, BranchName("branch", strings.Repeat("é", MaxBranchNameBytes/2+1)), errs.ErrTooLarge, "branch")
}

func TestLinkURL(t *testing.T) {
	cases := []struct {
		url  string
		want *errs.Error
	}{
		{"https://github.com/o/r/pull/1", nil},
		{"http://example.com", nil},
		{"HTTPS://example.com/a?b=c#d", nil},
		{"http://127.0.0.1:8080/x", nil},
		{"ftp://example.com/file", errs.ErrInvalidInput},
		{"javascript:alert(1)", errs.ErrInvalidInput},
		{"file:///etc/passwd", errs.ErrInvalidInput},
		{"mailto:a@example.com", errs.ErrInvalidInput},
		{"//example.com/a", errs.ErrInvalidInput},
		{"example.com", errs.ErrInvalidInput},
		{"https://", errs.ErrInvalidInput},
		{"https:///path", errs.ErrInvalidInput},
		{"https://:80/", errs.ErrInvalidInput},
		{"http://exa mple.com", errs.ErrInvalidInput},
		{" https://example.com", errs.ErrInvalidInput},
		{"https://example.com/%zz", errs.ErrInvalidInput},
		{"https://user:pass@example.com/x", errs.ErrInvalidInput},
		{"https://user@example.com/x", errs.ErrInvalidInput},
		{"https://@example.com/x", errs.ErrInvalidInput},
		{"https://example.com/@user:x?mail=a@b.c", nil},
		{"https://example.com/a b", errs.ErrInvalidInput},
		{"https://example.com/a\nb", errs.ErrInvalidInput},
		{"https://example.com/a\u009bb", errs.ErrInvalidInput},
		{"https://example.com/a\u2028b", errs.ErrInvalidInput},
		{"", errs.ErrInvalidInput},
	}
	for _, c := range cases {
		t.Run(c.url, func(t *testing.T) {
			expect(t, LinkURL(c.url), c.want, "link")
		})
	}
}

func TestPullRequestURL(t *testing.T) {
	for _, c := range []struct {
		url, owner, repo string
		number           int64
	}{
		{"https://github.com/DevlynZion/Giraffe.JobBoard/pull/37", "DevlynZion", "Giraffe.JobBoard", 37},
		{"https://github.com/o/r/pull/1", "o", "r", 1},
		{"https://github.com/my-org/.github/pull/9223372036854775807", "my-org", ".github", 9223372036854775807},
		{"https://github.com/dev_corp/a_b-c/pull/5", "dev_corp", "a_b-c", 5},
	} {
		t.Run(c.url, func(t *testing.T) {
			owner, repo, number, err := PullRequestURL(c.url)
			if err != nil || owner != c.owner || repo != c.repo || number != c.number {
				t.Errorf("PullRequestURL = %q, %q, %d, %v", owner, repo, number, err)
			}
		})
	}
	for _, url := range []string{
		"",
		"ftp://github.com/o/r/pull/1",
		"http://github.com/o/r/pull/1",
		"https://www.github.com/o/r/pull/1",
		"https://github.com.evil.example/o/r/pull/1",
		"https://user@github.com/o/r/pull/1",
		"https://github.com:443/o/r/pull/1",
		"https://gitlab.com/o/r/pull/1",
		"https://github.com/o/r/pulls/1",
		"https://github.com/o/r/issues/1",
		"https://github.com/o/pull/1",
		"https://github.com/o/r/pull/",
		"https://github.com/o/r/pull/0",
		"https://github.com/o/r/pull/01",
		"https://github.com/o/r/pull/x",
		"https://github.com/o/r/pull/9223372036854775808",
		"https://github.com/o/r/pull/1/",
		"https://github.com/o/r/pull/1/files",
		"https://github.com/o/r/pull/1?w=1",
		"https://github.com/o/r/pull/1#discussion",
		"https://github.com/o/../pull/1",
		"https://github.com/-o/r/pull/1",
		"https://github.com/o/r%2Fx/pull/1",
	} {
		t.Run("refuses "+url, func(t *testing.T) {
			_, _, _, err := PullRequestURL(url)
			expect(t, err, errs.ErrInvalidInput, "link")
		})
	}
}

func TestLinkURLLength(t *testing.T) {
	prefix := "https://example.com/"
	atLimit := prefix + strings.Repeat("a", MaxLinkURLRunes-len(prefix))
	expect(t, LinkURL(atLimit), nil, "")
	expect(t, LinkURL(atLimit+"a"), errs.ErrTooLarge, "link")
}

func TestRuneLimits(t *testing.T) {
	cases := []struct {
		field string
		check func(string) error
		limit int
	}{
		{"title", Title, MaxTitleRunes},
		{"subtask", SubtaskText, MaxSubtaskTextRunes},
		{"label", LabelName, MaxLabelNameRunes},
		{"close_reason", CloseReason, MaxCloseReasonRunes},
		{"q", SearchText, MaxSearchTextRunes},
		{"reason", RedactionReason, MaxRedactReasonRunes},
	}
	for _, c := range cases {
		t.Run(c.field, func(t *testing.T) {
			expect(t, c.check(strings.Repeat("a", c.limit)), nil, "")
			expect(t, c.check(strings.Repeat("界", c.limit)), nil, "")
			expect(t, c.check(strings.Repeat("a", c.limit+1)), errs.ErrTooLarge, c.field)
			expect(t, c.check(strings.Repeat("界", c.limit+1)), errs.ErrTooLarge, c.field)
			expect(t, c.check(""), errs.ErrInvalidInput, c.field)
			expect(t, c.check("a\xff"), errs.ErrInvalidInput, c.field)
		})
	}
}

func TestLabelNameRefusesControlCharacters(t *testing.T) {
	for _, name := range []string{"a\nb", "\t", "a\x00", "\x1b[31mred", "a\x7f", "a\u0085b"} {
		expect(t, LabelName(name), errs.ErrInvalidInput, "label")
	}
	expect(t, LabelName("area: UI/UX é"), nil, "")
}

func TestNewLabelNameRefusesDotSegments(t *testing.T) {
	for _, name := range []string{".", "..", "", "a\nb"} {
		expect(t, NewLabelName(name), errs.ErrInvalidInput, "label")
	}
	expect(t, NewLabelName(strings.Repeat("a", MaxLabelNameRunes+1)), errs.ErrTooLarge, "label")
	for _, name := range []string{"...", "v1.2", ".a", "a.."} {
		expect(t, NewLabelName(name), nil, "")
	}
	for _, name := range []string{".", ".."} {
		expect(t, LabelName(name), nil, "")
	}
}

func TestCloseReasonRefusesControlCharacters(t *testing.T) {
	for _, reason := range []string{"a\nb", "\x1b[31mred"} {
		expect(t, CloseReason(reason), errs.ErrInvalidInput, "close_reason")
	}
	expect(t, CloseReason("won't do"), nil, "")
}

func TestSearchTextRefusesControlCharacters(t *testing.T) {
	for _, text := range []string{"a\nb", "a\x00b", "\x1b[31mred"} {
		expect(t, SearchText(text), errs.ErrInvalidInput, "q")
	}
	expect(t, SearchText(`"login" OR (é*)`), nil, "")
}

func TestRedactionReasonRefusesControlCharacters(t *testing.T) {
	for _, reason := range []string{"a\nb", "\x1b[31mred"} {
		expect(t, RedactionReason(reason), errs.ErrInvalidInput, "reason")
	}
	expect(t, RedactionReason("leaked token"), nil, "")
}

func TestSubtaskTextRefusesControlCharacters(t *testing.T) {
	for _, text := range []string{"a\nb", "\t", "\x00", "\x1b[31mred", "a\u0085b", "a\u2028b", "a\u2029b"} {
		expect(t, SubtaskText(text), errs.ErrInvalidInput, "subtask")
	}
	expect(t, SubtaskText("Write the docs: é, 界"), nil, "")
}

func TestByteLimits(t *testing.T) {
	cases := []struct {
		field string
		check func(string) error
		limit int
	}{
		{"description", Description, MaxDescriptionBytes},
		{"comment", Comment, MaxCommentBytes},
	}
	for _, c := range cases {
		t.Run(c.field, func(t *testing.T) {
			expect(t, c.check(""), nil, "")
			expect(t, c.check(strings.Repeat("a", c.limit)), nil, "")
			expect(t, c.check(strings.Repeat("a", c.limit+1)), errs.ErrTooLarge, c.field)
			expect(t, c.check(strings.Repeat("界", c.limit/3+1)), errs.ErrTooLarge, c.field)
			expect(t, c.check("a\xff"), errs.ErrInvalidInput, c.field)
		})
	}
}

func TestCountLimits(t *testing.T) {
	cases := []struct {
		field string
		check func(int) error
		limit int
	}{
		{"labels", LabelCount, MaxLabelsPerTicket},
		{"subtasks", SubtaskCount, MaxSubtasksPerTicket},
		{"links", LinkCount, MaxLinksPerTicket},
	}
	for _, c := range cases {
		t.Run(c.field, func(t *testing.T) {
			expect(t, c.check(0), nil, "")
			expect(t, c.check(c.limit), nil, "")
			expect(t, c.check(c.limit+1), errs.ErrTooLarge, c.field)
			expect(t, c.check(-1), errs.ErrInvalidInput, c.field)
		})
	}
}

func TestLimitValues(t *testing.T) {
	cases := map[string][2]int{
		"title":        {MaxTitleRunes, 200},
		"description":  {MaxDescriptionBytes, 65536},
		"comment":      {MaxCommentBytes, 65536},
		"labels":       {MaxLabelsPerTicket, 100},
		"subtasks":     {MaxSubtasksPerTicket, 100},
		"links":        {MaxLinksPerTicket, 100},
		"subtask text": {MaxSubtaskTextRunes, 500},
		"label name":   {MaxLabelNameRunes, 50},
		"close reason": {MaxCloseReasonRunes, 200},
		"search text":  {MaxSearchTextRunes, 200},
		"redaction":    {MaxRedactReasonRunes, 200},
		"branch name":  {MaxBranchNameBytes, 255},
		"link URL":     {MaxLinkURLRunes, 2048},
	}
	for name, c := range cases {
		if c[0] != c[1] {
			t.Errorf("%s limit is %d, want %d", name, c[0], c[1])
		}
	}
}

func TestErrorNamesFieldAndLimit(t *testing.T) {
	err := Title(strings.Repeat("a", MaxTitleRunes+1))
	if got, want := err.Error(), "too large: field title; must be at most 200 characters"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
