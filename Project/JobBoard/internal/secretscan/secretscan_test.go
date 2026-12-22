package secretscan

import (
	"fmt"
	"strings"
	"testing"
)

const fakeBody = "FAKEfake0123456789FAKEfake0123456789"

func fake(prefix string) string {
	return prefix + fakeBody
}

func TestEachPatternIsDetected(t *testing.T) {
	cases := []struct {
		name   string
		secret string
		kind   Kind
	}{
		{"jobboard token", fake("jbt" + "_"), KindJobBoardToken},
		{"jobboard enrollment credential", fake("jbe" + "_"), KindJobBoardToken},
		{"github personal token", fake("gh" + "p_"), KindGitHubToken},
		{"github oauth token", fake("gh" + "o_"), KindGitHubToken},
		{"github user token", fake("gh" + "u_"), KindGitHubToken},
		{"github server token", fake("gh" + "s_"), KindGitHubToken},
		{"github refresh token", fake("gh" + "r_"), KindGitHubToken},
		{"github fine-grained token", fake("github" + "_pat_"), KindGitHubToken},
		{"aws access key", "AK" + "IA" + "FAKEFAKE01234567", KindAWSAccessKey},
		{"slack bot token", fake("xo" + "xb-"), KindSlackToken},
		{"slack user token", fake("xo" + "xp-"), KindSlackToken},
		{"slack app token", fake("xo" + "xa-"), KindSlackToken},
		{"pem private key", "-----BEGIN " + "PRIVATE KEY-----", KindPrivateKey},
		{"pem rsa private key", "-----BEGIN RSA " + "PRIVATE KEY-----", KindPrivateKey},
		{"pem openssh private key", "-----BEGIN OPENSSH " + "PRIVATE KEY-----", KindPrivateKey},
		{"pem encrypted private key", "-----BEGIN ENCRYPTED " + "PRIVATE KEY-----", KindPrivateKey},
		{"pgp private key block", "-----BEGIN PGP " + "PRIVATE KEY BLOCK-----", KindPrivateKey},
		{"anthropic key", fake("sk-" + "ant-api03-"), KindAnthropicKey},
		{"openai key", fake("sk" + "-"), KindOpenAIKey},
		{"openai project key", fake("sk" + "-proj-"), KindOpenAIKey},
		{"generic after token", "token: " + fakeBody, KindGenericSecret},
		{"generic after secret", "client_secret=" + fakeBody, KindGenericSecret},
		{"generic after password", `password = "` + fakeBody + `"`, KindGenericSecret},
		{"generic after api_key", "api_key: '" + fakeBody + "'", KindGenericSecret},
		{"generic after env name", "export MY_SERVICE_TOKEN=" + fakeBody, KindGenericSecret},
		{"generic in prose", "the secret is " + fakeBody, KindGenericSecret},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			text := "before " + c.secret + " after"
			got := Scan(text)
			if len(got) == 0 {
				t.Fatalf("no finding in %q", text)
			}
			for _, f := range got {
				if f.Kind != c.kind {
					t.Errorf("kind = %q, want %q (findings %v)", f.Kind, c.kind, got)
				}
			}
		})
	}
}

func TestOtherSlackTokensAreEachFound(t *testing.T) {
	text := fake("xo"+"xo-") + " " + fake("xo"+"xs-") + " " + fake("xo"+"xr-")
	got := Scan(text)
	if len(got) != 3 {
		t.Fatalf("Scan = %v, want 3 findings", got)
	}
	for _, f := range got {
		if f.Kind != KindSlackToken {
			t.Errorf("kind = %q, want %q", f.Kind, KindSlackToken)
		}
	}
}

func TestBase64ValueWithSlashAndPlusIsFlagged(t *testing.T) {
	cases := []string{
		"token: " + "FAKE/fake+0123456789/FAKE+fake0123456789==",
		"secret=" + "eyJGQUtFIjoiZmFrZSJ9.RkFLRWZha2UwMTIzNDU2Nzg5.c2lnbmF0dXJlMDEy",
		"token: " + "FAKE/fake+0123456789/FAKE+fake0123456789==.",
		"The api_key is " + "FAKE/fake+0123456789/FAKE+fake0123456789==. Rotate it.",
		"password: " + "FAKEfake0123456789/FAKEfake0123456789.",
		"(the secret is " + "FAKE/fake+0123456789/FAKE+fake0123456789==), see above",
		"secret: \"" + "FAKE/fake+0123456789/FAKE+fake0123456789==\";",
		"token: " + fakeBody + ".prod",
	}
	for _, text := range cases {
		got := Scan(text)
		if len(got) != 1 || got[0].Kind != KindGenericSecret {
			t.Errorf("Scan(%q) = %v, want one %s", text, got, KindGenericSecret)
		}
	}
}

func TestOffsetPointsAtTheSecret(t *testing.T) {
	secret := fake("gh" + "p_")
	text := "Use " + secret + " to push."
	got := Scan(text)
	want := []Finding{{Kind: KindGitHubToken, Offset: strings.Index(text, secret)}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("Scan = %v, want %v", got, want)
	}
}

func TestGenericOffsetPointsAtTheValueNotTheKeyword(t *testing.T) {
	text := "password: " + fakeBody
	got := Scan(text)
	if len(got) != 1 || got[0].Offset != len("password: ") {
		t.Fatalf("Scan = %v, want one finding at %d", got, len("password: "))
	}
}

func TestEachSecretIsReportedOnce(t *testing.T) {
	cases := map[string]Kind{
		"token: " + fake("gh"+"p_"):     KindGitHubToken,
		"api_key=" + fake("sk-"+"ant-"): KindAnthropicKey,
		"secret: " + fake("jbt"+"_"):    KindJobBoardToken,
	}
	for text, kind := range cases {
		got := Scan(text)
		if len(got) != 1 || got[0].Kind != kind {
			t.Errorf("Scan(%q) = %v, want one %s", text, got, kind)
		}
	}
}

func TestSeveralSecretsAreAllFoundInOrder(t *testing.T) {
	a := fake("gh" + "p_")
	b := "AK" + "IA" + "FAKEFAKE01234567"
	text := a + "\n" + b
	got := Scan(text)
	want := []Finding{{KindGitHubToken, 0}, {KindAWSAccessKey, len(a) + 1}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("Scan = %v, want %v", got, want)
	}
}

func TestPrefixesInsideLongerWordsAreNotFlagged(t *testing.T) {
	cases := []string{
		"x" + fake("gh"+"p_"),
		"AK" + "IA" + "FAKEFAKE01234567EXTRA",
		"task" + fake("-"),
		"my-sk-feature-branch-name-that-is-long-enough-to-match",
	}
	for _, text := range cases {
		if got := Scan(text); len(got) != 0 {
			t.Errorf("Scan(%q) = %v, want none", text, got)
		}
	}
}

func TestOrdinaryTextIsNotFlagged(t *testing.T) {
	cases := []string{
		"",
		"Add a retry to the claim heartbeat so agents keep their tickets when the network drops for a moment.",
		"## Steps\n- [ ] Write the migration\n- [x] Review `internal/store`\n\n```go\nfunc main() {}\n```",
		"See https://github.com/DevlynZion/Giraffe.JobBoard/pull/127/files#diff-0123456789abcdef and https://example.com/a/b?c=d&e=f",
		"Fixed in commit 5358a7b0c1d2e3f4a5b6c7d8e9f0a1b2c3d4e5f6.",
		"token rotation landed in 5358a7b0c1d2e3f4a5b6c7d8e9f0a1b2c3d4e5f6",
		"Reverts 737df83.",
		"Ticket 550e8400-e29b-41d4-a716-446655440000 is blocked.",
		"token id: 550e8400-e29b-41d4-a716-446655440000",
		"Rotate the API token and reset the password before the release; the secret store is documented in Document/Security.md.",
		"password: hunter2",
		"token: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"secret: supercalifragilisticexpialidocious-and-more",
		"-----BEGIN PUBLIC KEY-----",
		"-----BEGIN CERTIFICATE-----",
		"JobBoard tokens start with jbt_ and GitHub tokens with ghp_ or github_pat_.",
		"The token file lives at /home/user/.config/jobboard/credentials/file.json",
		"token = example.com/a/very/long/path/segment/v12/item99",
		"password: Document/Security-Guide-2026-Section4.md",
		"token: /internal/service/board/claim_next_v2_handler_test.go",
		"See token: /internal/service/board/claim_next_v2_handler_test.go.",
		"The password: Document/Security-Guide-2026-Section4.md, then rotate.",
		"token: auth-service-0123456789.eu-west-1.internal.example.com",
	}
	for _, text := range cases {
		if got := Scan(text); len(got) != 0 {
			t.Errorf("Scan(%q) = %v, want none", text, got)
		}
	}
}

func TestFindingsNeverExposeTheSecret(t *testing.T) {
	secret := fake("gh" + "p_")
	for _, f := range Scan("token " + secret) {
		for _, s := range []string{f.String(), fmt.Sprint(f), fmt.Sprintf("%+v", f), fmt.Sprintf("%#v", f)} {
			if strings.Contains(s, fakeBody) || strings.Contains(s, secret) {
				t.Errorf("finding output %q contains the secret", s)
			}
		}
	}
}

func TestFindingString(t *testing.T) {
	got := Finding{Kind: KindAWSAccessKey, Offset: 12}.String()
	if got != "aws_access_key at byte 12" {
		t.Fatalf("String = %q", got)
	}
}
