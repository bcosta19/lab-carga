package api

import (
	"bytes"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// logLimit is how much of the end of a log the panel shows: some logs are GBs (a
// k6 dumping an error per request) and the browser does not need more than this.
const logLimit = 1 << 20

// LogLine is a log line already classified for the panel viewer.
type LogLine struct {
	// secao (step start), passo (==> from the lab), aviso, erro, ok,
	// ruido (Docker output in the test log; stack trace in the app log) or texto.
	Type   string `json:"tipo"`
	Time   string `json:"hora,omitempty"`
	Source string `json:"fonte,omitempty"` // compose service, in the app log
	Text   string `json:"texto"`
}

var (
	reANSI       = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)
	reStep       = regexp.MustCompile(`^==> (\d\d:\d\d:\d\d) (.*)$`)
	reLogfmt     = regexp.MustCompile(`^time="([^"]+)" level=(\w+) msg="((?:[^"\\]|\\.)*)"(.*)$`)
	reErrorField = regexp.MustCompile(`\berror="((?:[^"\\]|\\.)*)"`)
	reBuildkit   = regexp.MustCompile(`^#\d+ `)
	reCompose    = regexp.MustCompile(`^\s*(Container|Network|Volume|Image)\s+\S+\s+(Creating|Created|Starting|Started|Waiting|Healthy|Running|Recreate|Recreated|Stopping|Stopped|Removing|Removed|Building|Built|Pulling|Pulled|Exited)\s*$`)
	reSource     = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9_.-]*)\s+\| ?(.*)$`)
	reStack      = regexp.MustCompile(`^(#\d+ |\s+at |\[stacktrace\]|Stack trace:|"\}?$)`)
	reError      = regexp.MustCompile(`(?i)^\s*(erro|error|fatal|panic)\b|\bERROR\b|\bFATAL\b|\bCRITICAL\b|\bFAIL\s*$|SQLSTATE\[|npm ERR!|did not complete successfully|Exception\b`)
	reWarning    = regexp.MustCompile(`\bWARN(ING)?\b|(?i)\bdeprecated\b`)
	reOK         = regexp.MustCompile(`\bDONE\s*$`)
)

// classify splits a log chunk into lines for the panel. app indicates the
// application log (docker compose logs), whose lines carry the service up front.
func classify(chunk []byte, app bool) []LogLine {
	var lines []LogLine
	for _, l := range strings.Split(strings.ToValidUTF8(string(chunk), "\uFFFD"), "\n") {
		// Progress bars rewrite the line with \r; the last state wins.
		if i := strings.LastIndexByte(strings.TrimRight(l, "\r"), '\r'); i >= 0 {
			l = l[i+1:]
		}
		l = strings.TrimRight(reANSI.ReplaceAllString(l, ""), " \t\r")
		if strings.TrimSpace(l) == "" {
			continue
		}
		if app {
			lines = append(lines, appLine(l))
		} else {
			lines = append(lines, testLine(l))
		}
	}
	return lines
}

func testLine(l string) LogLine {
	if name, ok := strings.CutPrefix(l, "######## "); ok {
		return LogLine{Type: "secao", Text: name}
	}
	if m := reStep.FindStringSubmatch(l); m != nil {
		return LogLine{Type: "passo", Time: m[1], Text: m[2]}
	}
	if m := reLogfmt.FindStringSubmatch(l); m != nil {
		// k6 output: time="..." level=warning msg="..." error="...".
		ln := LogLine{Type: "texto", Text: unescape(m[3])}
		if t, err := time.Parse(time.RFC3339, m[1]); err == nil {
			ln.Time = t.Local().Format("15:04:05")
		}
		if e := reErrorField.FindStringSubmatch(m[4]); e != nil && !strings.Contains(ln.Text, unescape(e[1])) {
			ln.Text += ": " + unescape(e[1])
		}
		switch m[2] {
		case "warning":
			ln.Type = "aviso"
		case "error", "fatal", "panic":
			ln.Type = "erro"
		}
		return ln
	}
	if text, ok := strings.CutPrefix(l, "aviso: "); ok {
		return LogLine{Type: "aviso", Text: text}
	}
	if reBuildkit.MatchString(l) || reCompose.MatchString(l) {
		if strings.Contains(l, "ERROR") || strings.Contains(l, "did not complete successfully") {
			return LogLine{Type: "erro", Text: l}
		}
		return LogLine{Type: "ruido", Text: l}
	}
	return LogLine{Type: typeByContent(l), Text: l}
}

func appLine(l string) LogLine {
	var ln LogLine
	if m := reSource.FindStringSubmatch(l); m != nil {
		ln.Source, l = m[1], m[2]
	}
	ln.Text = l
	if strings.TrimSpace(l) == "" || reStack.MatchString(l) {
		ln.Type = "ruido"
	} else {
		ln.Type = typeByContent(l)
	}
	return ln
}

func typeByContent(l string) string {
	switch {
	case reError.MatchString(l):
		return "erro"
	case reWarning.MatchString(l):
		return "aviso"
	case reOK.MatchString(l):
		return "ok"
	}
	return "texto"
}

func unescape(s string) string {
	if u, err := strconv.Unquote(`"` + s + `"`); err == nil {
		return u
	}
	return s
}

// logReader follows a log file from a position and delivers only complete lines;
// the position after the last delivered line is the SSE event id, which the
// browser uses to resume where it left off when reconnecting.
type logReader struct {
	file    string
	app     bool
	read    int64  // bytes of the file already received, including the incomplete line
	pending []byte // received but not yet delivered
	omitted int64  // bytes skipped to respect logLimit
}

// catchUp reads from the file what has not been received yet (up to the end of file).
func (l *logReader) catchUp() {
	f, err := os.Open(l.file)
	if err != nil {
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() <= l.read {
		return
	}
	start := l.read
	if st.Size()-start > logLimit {
		start = st.Size() - logLimit
	}
	buf := make([]byte, st.Size()-start)
	n, _ := f.ReadAt(buf, start)
	buf = buf[:n]
	if start > l.read {
		// Skipped a chunk: drop what was pending and the line cut in half.
		cut := bytes.IndexByte(buf, '\n') + 1
		l.omitted += start - l.read + int64(len(l.pending)) + int64(cut)
		l.pending, buf = nil, buf[cut:]
		start += int64(cut)
	}
	l.pending = append(l.pending, buf...)
	l.read = start + int64(len(buf))
}

// receive appends a chunk published by the log writer, starting at pos.
func (l *logReader) receive(pos int64, data []byte) {
	end := pos + int64(len(data))
	switch {
	case end <= l.read:
		return // already read from the file
	case pos > l.read:
		l.catchUp() // missed chunks: the file has everything
		return
	}
	l.pending = append(l.pending, data[l.read-pos:]...)
	l.read = end
	if len(l.pending) > logLimit {
		cut := bytes.IndexByte(l.pending[len(l.pending)-logLimit:], '\n') + 1 + len(l.pending) - logLimit
		l.omitted += int64(cut)
		l.pending = append([]byte(nil), l.pending[cut:]...)
	}
}

// lines delivers the complete received lines (all: including the last one, without
// \n) and the file position right after them.
func (l *logReader) lines(all bool) ([]LogLine, int64) {
	cut := bytes.LastIndexByte(l.pending, '\n') + 1
	if all {
		cut = len(l.pending)
	}
	lines := classify(l.pending[:cut], l.app)
	l.pending = append([]byte(nil), l.pending[cut:]...)
	return lines, l.read - int64(len(l.pending))
}

// readLog returns the end of the file (up to logLimit) already classified, the
// bytes omitted from the start, and the position after the last complete line.
func readLog(file string, app, all bool) ([]LogLine, int64, int64) {
	l := &logReader{file: file, app: app}
	l.catchUp()
	lines, pos := l.lines(all)
	return lines, l.omitted, pos
}
