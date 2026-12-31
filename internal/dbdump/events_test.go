package dbdump

import (
	"io"
	"strings"
	"testing"
	slow "testing/iotest"
)

func TestEventsAreLeftOutOfATest(t *testing.T) {
	long := "INSERT INTO a VALUES ('" + strings.Repeat("x", 200<<10) + string(eventsBegin) + "');\n"
	events := string(eventsBegin) + " ;\nCREATE EVENT later DO DELETE FROM a ;;\n" + string(eventsEnd) + " ;\n"
	for name, c := range map[string][2]string{
		"events":      {"CREATE TABLE a;\n" + events + "CREATE PROCEDURE p;", "CREATE TABLE a;\nCREATE PROCEDURE p;"},
		"none":        {"CREATE TABLE a;\n", "CREATE TABLE a;\n"},
		"a long line": {long + events + long, long + long},
		"empty":       {"", ""},
	} {
		for _, r := range []io.Reader{strings.NewReader(c[0]), slow.OneByteReader(strings.NewReader(c[0]))} {
			got, err := io.ReadAll(WithoutEvents(r))
			if err != nil || string(got) != c[1] {
				t.Errorf("%s: %d bytes, %v", name, len(got), err)
			}
		}
	}
	if _, err := io.ReadAll(WithoutEvents(strings.NewReader("a;\n" + string(eventsBegin) + " ;\nCREATE EVENT"))); err == nil {
		t.Error("events without an end were accepted")
	}
}

func TestDumpChangesOnlyTheDatabaseItIsLoadedInto(t *testing.T) {
	in := "ALTER DATABASE `sh``op` CHARACTER SET latin1 COLLATE latin1_swedish_ci ;\nINSERT INTO `t` VALUES ('ALTER DATABASE `x` CHARACTER SET a COLLATE b ;');\nALTER DATABASE is text\n" + strings.Repeat("x", 100000) + "\n"
	got, err := io.ReadAll(intoDatabase(strings.NewReader(in), "`copy`"))
	if want := strings.Replace(in, "`sh``op`", "`copy`", 1); err != nil || string(got) != want {
		t.Errorf("got %.200q, %v", got, err)
	}
}
