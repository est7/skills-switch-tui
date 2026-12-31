package source

import "testing"

func TestSanitizeURLAndOutput(t *testing.T) {
	urlCases := []struct {
		in   string
		want string
	}{
		{in: "https://ci:s3cret-pw@example.invalid/owner/repo.git?token=tok#ref", want: "https://example.invalid/owner/repo.git"},
		{in: "https://tok@github.com/loaful/agentrig.git", want: "https://github.com/loaful/agentrig.git"},
		{in: "ssh://user:pass@git.example.com:2222/team/repo.git", want: "ssh://git.example.com:2222/team/repo.git"},
		{in: "git@github.com:loaful/agentrig.git", want: "git@github.com:loaful/agentrig.git"},
		{in: "ci:pw@example.invalid:owner/repo.git", want: "example.invalid:owner/repo.git"},
		{in: "https://github.com/loaful/agentrig.git", want: "https://github.com/loaful/agentrig.git"},
	}
	for _, tc := range urlCases {
		if got := SanitizeURL(tc.in); got != tc.want {
			t.Errorf("SanitizeURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	rawErr := "fatal: Authentication failed for 'https://ci:s3cret-pw@example.invalid/owner/repo.git/?token=abc'."
	gotErr := SanitizeOutput(rawErr)
	wantErr := "fatal: Authentication failed for 'https://example.invalid/owner/repo.git/'."
	if gotErr != wantErr {
		t.Errorf("SanitizeOutput() = %q, want %q", gotErr, wantErr)
	}
	if !isGitAuthFailure(rawErr) {
		t.Errorf("isGitAuthFailure(%q) = false, want true", rawErr)
	}
}
