package git

import (
	"reflect"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

const sampleDiff = `diff --git a/main.go b/main.go
index 1111111..2222222 100644
--- a/main.go
+++ b/main.go
@@ -1,3 +1,3 @@ package main
 one
-two
+deux
 three
@@ -10 +10,2 @@ func f() {
--- not a header
+--- also not a header
+++ nor this
diff --git a/new file.txt b/new file.txt
new file mode 100644
index 0000000..3333333
--- /dev/null
+++ b/new file.txt
@@ -0,0 +1 @@
+last
\ No newline at end of file
diff --git a/gone.txt b/gone.txt
deleted file mode 100644
index 4444444..0000000
--- a/gone.txt
+++ /dev/null
@@ -1,2 +0,0 @@
-a
-b
diff --git a/logo.png b/logo.png
new file mode 100644
index 0000000..5555555
Binary files /dev/null and b/logo.png differ
diff --git "a/tab\there.txt" "b/tab\there.txt"
index 6666666..7777777 100644
--- "a/tab\there.txt"
+++ "b/tab\there.txt"
@@ -1 +1 @@
-x
\ No newline at end of file
+y
diff --git a/run.sh b/run.sh
old mode 100644
new mode 100755
`

func TestParseDiff(t *testing.T) {
	files, err := parseDiff("svc", sampleDiff)
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.FileDiff{
		{Repo: "svc", OldPath: "main.go", NewPath: "main.go", Hunks: []domain.Hunk{
			{OldStart: 1, OldLines: 3, NewStart: 1, NewLines: 3, Section: "package main", Lines: []domain.DiffLine{
				{Kind: domain.LineContext, OldNo: 1, NewNo: 1, Text: "one"},
				{Kind: domain.LineRemoved, OldNo: 2, Text: "two"},
				{Kind: domain.LineAdded, NewNo: 2, Text: "deux"},
				{Kind: domain.LineContext, OldNo: 3, NewNo: 3, Text: "three"},
			}},
			{OldStart: 10, OldLines: 1, NewStart: 10, NewLines: 2, Section: "func f() {", Lines: []domain.DiffLine{
				{Kind: domain.LineRemoved, OldNo: 10, Text: "-- not a header"},
				{Kind: domain.LineAdded, NewNo: 10, Text: "--- also not a header"},
				{Kind: domain.LineAdded, NewNo: 11, Text: "++ nor this"},
			}},
		}},
		{Repo: "svc", NewPath: "new file.txt", Status: domain.FileAdded, Hunks: []domain.Hunk{
			{OldStart: 0, OldLines: 0, NewStart: 1, NewLines: 1, Lines: []domain.DiffLine{
				{Kind: domain.LineAdded, NewNo: 1, Text: "last", NoNewlineAtEnd: true},
			}},
		}},
		{Repo: "svc", OldPath: "gone.txt", Status: domain.FileDeleted, Hunks: []domain.Hunk{
			{OldStart: 1, OldLines: 2, NewStart: 0, NewLines: 0, Lines: []domain.DiffLine{
				{Kind: domain.LineRemoved, OldNo: 1, Text: "a"},
				{Kind: domain.LineRemoved, OldNo: 2, Text: "b"},
			}},
		}},
		{Repo: "svc", NewPath: "logo.png", Status: domain.FileAdded, Binary: true},
		{Repo: "svc", OldPath: "tab\there.txt", NewPath: "tab\there.txt", Hunks: []domain.Hunk{
			{OldStart: 1, OldLines: 1, NewStart: 1, NewLines: 1, Lines: []domain.DiffLine{
				{Kind: domain.LineRemoved, OldNo: 1, Text: "x", NoNewlineAtEnd: true},
				{Kind: domain.LineAdded, NewNo: 1, Text: "y"},
			}},
		}},
		{Repo: "svc", OldPath: "run.sh", NewPath: "run.sh"},
	}
	if len(files) != len(want) {
		t.Fatalf("%d files, want %d: %+v", len(files), len(want), files)
	}
	for index := range want {
		if !reflect.DeepEqual(files[index], want[index]) {
			t.Errorf("file %d\n got %+v\nwant %+v", index, files[index], want[index])
		}
	}
}

func TestParseDiffEmpty(t *testing.T) {
	files, err := parseDiff("svc", "")
	if err != nil || len(files) != 0 {
		t.Errorf("files %v, err %v", files, err)
	}
}

func TestParseDiffRejectsTruncatedHunk(t *testing.T) {
	truncated := "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,2 +1,2 @@\n a\ndiff --git a/y b/y\n"
	if _, err := parseDiff("svc", truncated); err == nil {
		t.Error("truncated hunk accepted")
	}
}

func TestHeaderPath(t *testing.T) {
	for header, want := range map[string]string{
		"a/x b/x":                     "x",
		"a/dir/with b/ b/dir/with b/": "dir/with b/",
		"a/x b/y":                     "",
		`"a/t\tx" "b/t\tx"`:           "t\tx",
	} {
		if got := headerPath(header); got != want {
			t.Errorf("headerPath(%q) = %q, want %q", header, got, want)
		}
	}
}
