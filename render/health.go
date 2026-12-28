// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package render

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/blairham/stack-spec/stack"
)

// The healthcheck timing used where the stack's readiness leaves it unset.
const (
	DefaultInterval = 2 * time.Second
	DefaultTimeout  = 2 * time.Second
	DefaultRetries  = 3
)

// probeHost is where a probe reaches the service: inside its own container.
const probeHost = "127.0.0.1"

// healthcheck renders a service's readiness. HTTP and TCP probes become a
// shell test that uses whichever probe tool the image has.
func healthcheck(rd *stack.Readiness, ports []stack.Port) *cHealth {
	h := &cHealth{
		Interval: duration(rd.Interval, DefaultInterval),
		Timeout:  duration(rd.Timeout, DefaultTimeout),
		Retries:  rd.Retries,
	}
	if h.Retries == 0 {
		h.Retries = DefaultRetries
	}
	if rd.StartPeriod > 0 {
		h.StartPeriod = rd.StartPeriod.String()
	}
	wait := int(math.Ceil(nonZero(rd.Timeout, DefaultTimeout).Seconds()))
	switch {
	case rd.HTTP != nil:
		h.Test = []string{"CMD-SHELL", httpProbe(probePort(rd.HTTP.Port, ports), rd.HTTP.Path, wait)}
	case rd.TCP != nil:
		h.Test = []string{"CMD-SHELL", tcpProbe(probePort(rd.TCP.Port, ports), wait)}
	default:
		h.Test = append([]string{"CMD"}, rd.Exec...)
	}
	return h
}

func nonZero(d, def time.Duration) time.Duration {
	if d <= 0 {
		return def
	}
	return d
}

func duration(d, def time.Duration) string { return nonZero(d, def).String() }

// probePort resolves a probe's port, a number or a port name, to the
// container port. The stack's validation has checked it names one.
func probePort(port string, ports []stack.Port) int {
	if n, err := strconv.Atoi(port); err == nil {
		return n
	}
	for _, p := range ports {
		if p.Name == port {
			return p.Container
		}
	}
	return 0
}

// shQuote quotes s for a POSIX shell.
func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// httpProbe is a shell test that succeeds when GET path on port answers 2xx
// or 3xx, using the first of wget, curl, nc and bash the image has.
func httpProbe(port int, path string, wait int) string {
	url := fmt.Sprintf("http://%s:%d%s", probeHost, port, path)
	req := "GET " + strings.ReplaceAll(path, "%", "%%") + ` HTTP/1.0\r\nHost: ` + probeHost + `\r\n\r\n`
	status := `grep -Eq '^HTTP/[0-9.]+ [23][0-9][0-9]'`
	lines := []string{
		"u=" + shQuote(url),
		"r=" + shQuote(req),
		`if command -v wget >/dev/null 2>&1; then exec wget -q -T ` + strconv.Itoa(wait) + ` -O /dev/null "$u"; fi`,
		`if command -v curl >/dev/null 2>&1; then exec curl -fsS -m ` + strconv.Itoa(wait) + ` -o /dev/null "$u"; fi`,
		`if command -v nc >/dev/null 2>&1; then printf "$r" | nc -w ` + strconv.Itoa(wait) + " " + probeHost + " " +
			strconv.Itoa(port) + ` | head -n 1 | ` + status + `; exit $?; fi`,
		`if command -v bash >/dev/null 2>&1; then bash -c 'exec 3<>/dev/tcp/` + probeHost + "/" + strconv.Itoa(port) +
			` && printf "$1" >&3 && head -n 1 <&3' _ "$r" | ` + status + `; exit $?; fi`,
		"echo " + shQuote("readiness: cannot probe "+url+": the image has none of wget, curl, nc and bash") + " >&2",
		"exit 1",
	}
	return strings.Join(lines, "\n")
}

// tcpProbe is a shell test that succeeds when port accepts a connection,
// trying each of nc, bash, wget and curl the image has.
func tcpProbe(port, wait int) string {
	addr := probeHost + ":" + strconv.Itoa(port)
	w := strconv.Itoa(wait)
	lines := []string{
		`found=`,
		`if command -v nc >/dev/null 2>&1; then found=1; nc -z -w ` + w + " " + probeHost + " " + strconv.Itoa(port) +
			` >/dev/null 2>&1 && exit 0; fi`,
		`if command -v bash >/dev/null 2>&1; then found=1; bash -c 'exec 3<>/dev/tcp/` + probeHost + "/" +
			strconv.Itoa(port) + `' >/dev/null 2>&1 && exit 0; fi`,
		// wget and curl speak HTTP: any answer, even an error, means the
		// port accepted the connection; only a failure to connect does not.
		`if command -v wget >/dev/null 2>&1; then found=1; out=$(wget -q -T ` + w + ` -O /dev/null http://` + addr +
			`/ 2>&1) && exit 0; case "$out" in *refused*|*"can't connect"*|*"unable to connect"*|*unreachable*) ;; *) exit 0;; esac; fi`,
		`if command -v curl >/dev/null 2>&1; then found=1; curl -s -m ` + w + ` -o /dev/null http://` + addr +
			`/; s=$?; [ "$s" -ne 7 ] && [ "$s" -ne 28 ] && exit 0; fi`,
		`if [ -z "$found" ]; then echo ` + shQuote(
			"readiness: cannot probe "+addr+": the image has none of nc, bash, wget and curl",
		) + ` >&2; exit 1; fi`,
		"echo " + shQuote("readiness: nothing accepts connections on "+addr) + " >&2",
		"exit 1",
	}
	return strings.Join(lines, "\n")
}
