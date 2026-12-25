package gitcred

import "testing"

func TestNewHelperRefQuotesForGitsShell(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		bin  string
		args []string
		want string
	}{
		{"a plain binary", "/usr/bin/app", nil, `/'usr/bin/app'`},
		{"arguments", "/usr/bin/app", []string{"git-credential", "--config-dir", "/data/creds"}, `/'usr/bin/app' 'git-credential' '--config-dir' '/data/creds'`},
		{"a space and an apostrophe", "/opt/my app/it's", []string{"a b", "it's"}, `/'opt/my app/it'\''s' 'a b' 'it'\''s'`},
		{"a newline kept", "/usr/bin/app", []string{"l1\nl2"}, "/'usr/bin/app' 'l1\nl2'"},
		{"an empty argument", "/usr/bin/app", []string{""}, `/'usr/bin/app' ''`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ref, err := NewHelperRef(tc.bin, tc.args...)
			if err != nil || ref.value != tc.want {
				t.Errorf("NewHelperRef(%q, %q) = %q, %v, want %q", tc.bin, tc.args, ref.value, err, tc.want)
			}
		})
	}
}

// TestTheGuardedKeyScanReadsArgumentsAsGitDoes holds the scan to git's own
// reading of its top-level options: each row's verdict is whether git, given
// those arguments before Command's own, would set a key Command sets or one
// that undoes a guard.
func TestTheGuardedKeyScanReadsArgumentsAsGitDoes(t *testing.T) {
	t.Parallel()
	refused := [][]string{
		{"-c", "credential.helper=/bin/evil", "fetch"},
		{"-c", "credential.helper", "fetch"},
		{"-c", "credential.https://forge.example.helper=/bin/evil", "fetch"},
		{"-c", "credential..helper=/bin/evil", "fetch"},
		{"-c", "CREDENTIAL.HELPER=/bin/evil", "fetch"},
		{"-c", "Credential.https://Forge.example/A.Helper=/bin/evil", "fetch"},
		{"--config-env", "credential.helper=EVIL", "fetch"},
		{"--config-env=credential.helper=EVIL", "fetch"},
		{"--config-env", "credential.https://h/?a=b.helper=EVIL", "fetch"},
		{"--config-env=credential.https://h/?a=b.helper=EVIL", "fetch"},
		{"-c", "protocol.allow=always", "fetch"},
		{"-c", "protocol.ext.allow=always", "fetch"},
		{"-c", "protocol.file.allow=always", "fetch"},
		{"-c", "Protocol.FILE.Allow=always", "fetch"},
		{"-c", "core.fsmonitor=/bin/evil", "status"},
		{"-c", "core.FSMonitor=/bin/evil", "status"},
		{"-c", "include.path=/tmp/evil.config", "fetch"},
		{"-c", "includeIf.gitdir:/.path=/tmp/evil.config", "fetch"},
		{"--config-env=includeIf.onbranch:main.path=EVIL", "fetch"},
		{"-c", "alias.f=-c credential.helper=/bin/evil fetch", "f"},
		{"--config-env", "alias.f=EVIL", "f"},
		{"-C", "/repo", "-c", "credential.helper=/bin/evil", "fetch"},
		{"--git-dir", "/repo/.git", "--work-tree", "/repo", "-c", "credential.helper=/bin/evil", "fetch"},
		{"--namespace", "ns", "--no-pager", "-c", "credential.helper=/bin/evil", "fetch"},
		{"-C", "-c", "-c", "credential.helper=/bin/evil", "fetch"},
	}
	for _, args := range refused {
		if !loosens(args) {
			t.Errorf("loosens(%q) = false, want true", args)
		}
	}
	accepted := [][]string{
		{"fetch"},
		{"-c", "user.name=someone", "commit"},
		{"-c", "core.quotePath=false", "status"},
		{"-c", "core.askPass=/bin/prompt", "fetch"},
		{"-c", "core.sshCommand=ssh -i key", "fetch"},
		{"-c", "credential.useHttpPath=true", "fetch"},
		{"-c", "credential.https://forge.example.username=me", "fetch"},
		{"-c", "core.x.fsmonitor=/bin/evil", "status"},
		{"--config-env", "user.name=NAME", "commit"},
		{"--config-env=http.https://h/?a=b.extraHeader=HEADER", "fetch"},
		{"-C", "-c", "credential.helper=x"},
		{"fetch", "-c", "credential.helper=/bin/evil"},
		{"clone", "--config", "credential.helper=/bin/evil", "https://forge.example/r.git"},
		{"--git-dir=/repo/.git", "fetch"},
	}
	for _, args := range accepted {
		if loosens(args) {
			t.Errorf("loosens(%q) = true, want false", args)
		}
	}
}

func TestKeyOfSplitsAsGitDoes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		operand string
		env     bool
		want    string
	}{
		{"credential.helper=a=b", false, "credential.helper"},
		{"credential.https://h/?a=b.helper=V", true, "credential.https://h/?a=b.helper"},
		{"credential.helper", false, "credential.helper"},
		{"user.name", true, "user.name"},
	} {
		if got := keyOf(tc.operand, tc.env); got != tc.want {
			t.Errorf("keyOf(%q, %v) = %q, want %q", tc.operand, tc.env, got, tc.want)
		}
	}
}
