package main

import (
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"factory/go/internal/hm"
)

const consoleUsage = "usage: hivemill console login | console logout"

// cmdConsole is `hivemill console login|logout`: sign-in for the editable pages of `hivemill obs`
// (docs/adr/0010-obs-console-writes.md). Owner only.
func cmdConsole(args []string, stdout, stderr io.Writer) int {
	env := hm.LoadEnv()
	if env.Actor != "" && env.Actor != "owner" {
		fmt.Fprintf(stderr, "hivemill: console is for the owner, not %s\n", env.Actor)
		return 3
	}
	if len(args) != 1 {
		fmt.Fprintln(stderr, consoleUsage)
		return 2
	}
	switch args[0] {
	case "login":
		r, err := hm.NewRunner(env, stdout)
		if err != nil {
			fmt.Fprintln(stderr, "hivemill:", err)
			return 1
		}
		defer r.Store.Close()
		tok, err := hm.ConsoleLogin(env, time.Now())
		if err != nil {
			fmt.Fprintln(stderr, "hivemill: console login:", err)
			return 1
		}
		host, note := consoleHost(r.Store.Cfg("obs_listen"))
		port, _ := strconv.Atoi(strings.TrimSpace(or(r.Store.Cfg("obs_port"), "7461")))
		u := url.URL{Scheme: "http", Host: net.JoinHostPort(host, strconv.Itoa(port)), Path: "/settings/login", RawQuery: url.Values{"t": {tok}}.Encode()}
		fmt.Fprintln(stdout, u.String())
		fmt.Fprintln(stdout, "Open it within 10 minutes; it works once. The session lasts 12 hours (`hivemill console logout` ends every session).")
		if note != "" {
			fmt.Fprintln(stdout, note)
		}
		return 0
	case "logout":
		n, err := hm.ConsoleLogout(env, time.Now())
		if err != nil {
			fmt.Fprintln(stderr, "hivemill: console logout:", err)
			return 1
		}
		fmt.Fprintf(stdout, "signed out %d session(s); unused sign-in links are revoked too\n", n)
		return 0
	}
	fmt.Fprintln(stderr, consoleUsage)
	return 2
}

// consoleHost is the host of the sign-in link: obs_listen, or this machine's loopback when obs listens on every
// address (then the owner may swap in the address they reach the page on).
func consoleHost(listen string) (string, string) {
	h := strings.TrimSpace(listen)
	switch {
	case h == "":
		return "127.0.0.1", ""
	case h == "0.0.0.0" || h == "::":
		return "127.0.0.1", "obs listens on every address: on another machine, replace 127.0.0.1 with the address you open the dashboard on."
	}
	return h, ""
}
