package verify

import (
	"database/sql"
	"fmt"
	_ "modernc.org/sqlite"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"factory/go/internal/shlex"
)

func (r *runState) cliSteps() {
	var factory string
	var env []string
	if !r.step("impl", func() (string, error) {
		var d string
		var err error
		factory, env, d, err = r.impl()
		return d, err
	}, false) {
		return
	}
	if !r.step("seed", func() (string, error) { return r.seed(factory, env) }, false) {
		return
	}
	for i, s := range r.cfg.Setup {
		argv, err := shlex.Split(s)
		name := "setup-" + strconv.Itoa(i+1)
		if !r.step(name, func() (string, error) {
			if err != nil {
				return "", fmt.Errorf("bad --setup %q: %w", s, err)
			}
			code, tail, rerr := r.execLog(name, factory, argv, r.tree, env)
			if rerr != nil {
				return "", rerr
			}
			if code != 0 {
				return "", fmt.Errorf("setup %q exit %d: %s", s, code, tail)
			}
			return fmt.Sprintf("exit=0 args=%q", s), nil
		}, false) {
			return
		}
	}
	code := -1
	if !r.step("run", func() (string, error) {
		so, err := os.Create(filepath.Join(r.out, "stdout.txt"))
		if err != nil {
			return "", couldNotRun("create stdout.txt: %w", err)
		}
		defer so.Close()
		se, err := os.Create(filepath.Join(r.out, "stderr.txt"))
		if err != nil {
			return "", couldNotRun("create stderr.txt: %w", err)
		}
		defer se.Close()
		code, err = r.exec(factory, r.cfg.Args, r.tree, env, so, se)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("exit=%d", code), nil
	}, false) {
		return
	}
	if !r.step("check-exit", func() (string, error) {
		if code != r.cfg.ExpectExit {
			return "", fmt.Errorf("exit code %d, expected %d", code, r.cfg.ExpectExit)
		}
		return fmt.Sprintf("exit=%d", code), nil
	}, false) {
		return
	}
	for _, c := range []struct {
		kind string
		file string
		res  []*regexp.Regexp
	}{{"stdout", "stdout.txt", r.cfg.ExpectStdout}, {"stderr", "stderr.txt", r.cfg.ExpectStderr}} {
		for i, re := range c.res {
			if !r.step(fmt.Sprintf("check-%s-%d", c.kind, i+1), func() (string, error) {
				b, err := os.ReadFile(filepath.Join(r.out, c.file))
				if err != nil {
					return "", couldNotRun("read %s: %w", c.file, err)
				}
				if !re.Match(b) {
					return "", fmt.Errorf("%s does not match /%s/", c.kind, re)
				}
				return "match=/" + re.String() + "/", nil
			}, false) {
				return
			}
		}
	}
}

func (r *runState) seed(bin string, env []string) (string, error) {
	code, tail, err := r.execLog("seed", bin, []string{"init", "--no-service"}, r.tree, env)
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", couldNotRun("hivemill init exit %d: %s", code, tail)
	}
	if r.cfg.Seed == "demo" {
		db, err := sql.Open("sqlite", filepath.Join(r.tmp, "db", "factory.db"))
		if err != nil {
			return "", couldNotRun("open demo DB: %w", err)
		}
		defer db.Close()
		_, err = db.ExecContext(r.ctx, `BEGIN;
INSERT INTO projects(id,name,repo_path,gh_repo,created) VALUES('demo','Demo','','example/demo','2026-01-01T00:00:00Z');
INSERT INTO goals(id,project_id,title,created,updated) VALUES('G-001','demo','Demo goal','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z');
INSERT INTO tasks(id,goal_id,title,spec,acceptance,created,updated) VALUES('T-0001','G-001','Demo task','A local verification fixture','1. Verify the fixture - cmd:true => exit 0','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z');
COMMIT;`)
		if err != nil {
			return "", couldNotRun("seed demo DB: %w", err)
		}
	}
	return "seed=" + r.cfg.Seed + " (native hivemill init)", nil
}

func (r *runState) impl() (string, []string, string, error) {
	goBin, err := r.lookPath("go")
	if err != nil {
		if h, ok := envValue(r.environ, "HOME"); ok {
			p := filepath.Join(h, ".local", "go", "bin", "go")
			if _, serr := os.Stat(p); serr == nil {
				goBin, err = p, nil
			}
		}
	}
	if err != nil {
		return "", nil, "", err
	}
	out := filepath.Join(r.tmp, "hivemill-go")
	// The build keeps the inherited cache environment (a cold cache under the temp HOME would be slow); no FACTORY_* leaks in.
	var benv []string
	for _, e := range r.environ {
		if k, _, _ := strings.Cut(e, "="); !strings.HasPrefix(k, "FACTORY_") {
			benv = append(benv, e)
		}
	}
	benv = append(benv, "GOTOOLCHAIN=local", "GOFLAGS=-mod=readonly", "GOPROXY=off")
	code, tail, err := r.execLog("build", goBin, []string{"build", "-o", out, "./cmd/hivemill"}, filepath.Join(r.tree, "go"), benv)
	if err != nil {
		return "", nil, "", err
	}
	if code != 0 {
		return "", nil, "", fmt.Errorf("go build exit %d: %s", code, tail)
	}
	return out, r.childEnv(), "impl=go", nil
}
