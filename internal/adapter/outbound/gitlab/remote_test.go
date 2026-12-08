package gitlab

import (
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

func TestParseRemote(t *testing.T) {
	cases := []struct {
		remoteURL string
		want      remoteLocation
	}{
		{"git@gitlab.com:group/sub/repo.git", remoteLocation{"gitlab.com", "group/sub/repo"}},
		{"gitlab.example.com:group/repo", remoteLocation{"gitlab.example.com", "group/repo"}},
		{"ssh://git@gitlab.example.com:2222/group/repo.git", remoteLocation{"gitlab.example.com", "group/repo"}},
		{"ssh://gitlab.example.com/a/b/c/d.git/", remoteLocation{"gitlab.example.com", "a/b/c/d"}},
		{"https://gitlab.com/group/sub/repo.git", remoteLocation{"gitlab.com", "group/sub/repo"}},
		{"https://oauth2:secret@gitlab.example.com:8443/group/repo", remoteLocation{"gitlab.example.com:8443", "group/repo"}},
		{"http://gitlab.local/group/repo.git", remoteLocation{"gitlab.local", "group/repo"}},
	}
	for _, testCase := range cases {
		got, err := parseRemote(testCase.remoteURL)
		if err != nil || got != testCase.want {
			t.Errorf("%s: %+v, %v; want %+v", testCase.remoteURL, got, err, testCase.want)
		}
	}
	for _, invalid := range []string{"", "/srv/git/repo.git", "file:///srv/git/repo.git", "https://gitlab.com/", "git@gitlab.com:"} {
		if got, err := parseRemote(invalid); err == nil {
			t.Errorf("%q parsed as %+v", invalid, got)
		}
	}
}

func TestLocateLine(t *testing.T) {
	hunks := "@@ -3,4 +3,5 @@ func main() {\n" +
		" three\n" + // old 3, new 3
		"-four\n" + // old 4
		"+four!\n" + // new 4
		"+four and a half\n" + // new 5
		" five\n" + // old 5, new 6
		" six\n" + // old 6, new 7
		"@@ -20,2 +21,1 @@\n" +
		" twenty\n" + // old 20, new 21
		"-twenty-one\n" + // old 21
		"\\ No newline at end of file\n"
	cases := []struct {
		name string
		side domain.DiffSide
		line int
		want diffLine
	}{
		{"before the hunks", domain.SideNew, 1, diffLine{lineUnchanged, 1, 1}},
		{"unchanged in hunk", domain.SideNew, 3, diffLine{lineUnchanged, 3, 3}},
		{"removed", domain.SideOld, 4, diffLine{lineRemoved, 4, 4}},
		{"added", domain.SideNew, 5, diffLine{lineAdded, 5, 5}},
		{"unchanged after change, new side", domain.SideNew, 6, diffLine{lineUnchanged, 5, 6}},
		{"unchanged after change, old side", domain.SideOld, 6, diffLine{lineUnchanged, 6, 7}},
		{"between hunks", domain.SideNew, 10, diffLine{lineUnchanged, 9, 10}},
		{"between hunks, old side", domain.SideOld, 10, diffLine{lineUnchanged, 10, 11}},
		{"second hunk removed", domain.SideOld, 21, diffLine{lineRemoved, 21, 22}},
		{"after the hunks", domain.SideOld, 30, diffLine{lineUnchanged, 30, 30}},
	}
	for _, testCase := range cases {
		if got := locateLine(hunks, testCase.side, testCase.line); got != testCase.want {
			t.Errorf("%s: %+v; want %+v", testCase.name, got, testCase.want)
		}
	}
	if got := locateLine("", domain.SideOld, 7); got != (diffLine{lineUnlocated, 7, 0}) {
		t.Errorf("no hunks: %+v", got)
	}
}
