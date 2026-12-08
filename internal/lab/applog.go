package lab

import (
	"bufio"
	"fmt"
	"io"
	"regexp"
	"strings"
)

const (
	// appLogHead and appLogTail bound the saved application log after the access
	// lines are dropped: the first lines hold the first occurrence of an error and
	// the last ones the state at the end of the run.
	appLogHead = 500
	appLogTail = 1500
	// appLogLineMax cuts giant lines (a serialized payload in a log) so one line does
	// not take the space of hundreds.
	appLogLineMax = 8 << 10
)

var (
	// composePrefix is the "service-1  | " that "docker compose logs" puts before each line.
	composePrefix = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*\s+\| ?`)
	// fpmAccess is the PHP-FPM access log (default format: `%R - %u %t "%m %r%Q%F" %s`),
	// which the php-fpm images send to stderr, one line per request.
	fpmAccess = regexp.MustCompile(`^\S+ - \S*\s+\[?\d{1,2}/[A-Za-z]{3}/\d{4}:\d\d:\d\d:\d\d [+-]\d{4}\]? "[A-Z]+ [^"]*" ([1-3]\d\d)\s*$`)
	// webAccess is the common/combined format of Apache and nginx.
	webAccess = regexp.MustCompile(`^\S+ \S+ \S+ \[[^\]]+\] "[A-Z]+ [^"]*" ([1-3]\d\d)(\s|$)`)
)

// isSuccessfulAccess reports whether the line is the access log of a request that
// ended with 1xx, 2xx or 3xx. 4xx and 5xx lines are kept: they are signal.
func isSuccessfulAccess(line string) bool {
	text := composePrefix.ReplaceAllString(line, "")
	return fpmAccess.MatchString(text) || webAccess.MatchString(text)
}

// filterAppLog reads "docker compose logs" and keeps what explains a failure:
// warnings, errors, stack traces, worker output and 4xx/5xx access lines. Under
// load the access lines of successful requests are most of the output, and with a
// plain "--tail" they push the errors of the whole measurement out of the file.
func filterAppLog(r io.Reader) (string, error) {
	var head, tail []string // tail is a ring once it is full
	var skippedAccess, skippedMiddle, oldest int
	keep := func(l string) {
		switch {
		case len(head) < appLogHead:
			head = append(head, l)
		case len(tail) < appLogTail:
			tail = append(tail, l)
		default:
			tail[oldest] = l // the oldest one goes to the middle
			oldest = (oldest + 1) % appLogTail
			skippedMiddle++
		}
	}
	br := bufio.NewReaderSize(r, 64<<10)
	var rerr error
	for {
		l, err := br.ReadString('\n')
		if l = strings.TrimRight(l, "\r\n"); strings.TrimSpace(l) != "" {
			switch {
			case isSuccessfulAccess(l):
				skippedAccess++
			case len(l) > appLogLineMax && !strings.Contains(l, slowRequestMarker):
				keep(l[:appLogLineMax] + "… (linha cortada)")
			default:
				keep(l)
			}
		}
		if err != nil {
			if err != io.EOF {
				rerr = err
			}
			break
		}
	}
	var out strings.Builder
	if skippedAccess > 0 {
		fmt.Fprintf(&out, "lab-carga: %d linhas de acesso de requisições bem-sucedidas (2xx/3xx) foram omitidas; erros, avisos, saída dos workers e respostas 4xx/5xx foram mantidos\n", skippedAccess)
	}
	for _, l := range head {
		out.WriteString(l + "\n")
	}
	if skippedMiddle > 0 {
		fmt.Fprintf(&out, "lab-carga: %d linhas do meio do log foram omitidas (ficaram as primeiras %d e as últimas %d)\n", skippedMiddle, appLogHead, appLogTail)
	}
	for i := range tail {
		out.WriteString(tail[(oldest+i)%len(tail)] + "\n")
	}
	return out.String(), rerr
}
