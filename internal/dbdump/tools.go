package dbdump

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/DevWizardHQ/snapback/internal/runner"
)

// Docker is the kind of program a source in a container needs on this server.
const Docker = "docker"

const lookTime = 20 * time.Second

// tools runs a database's own programs, on this server or in a container.
type tools struct {
	run       runner.Runner
	container string
	tempDir   string
	found     map[string]error
}

func (t *tools) Look(name string) error {
	if t.container == "" {
		return t.run.Look(name)
	}
	if err, ok := t.found[name]; ok {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), lookTime)
	defer cancel()
	err := t.run.Run(ctx, runner.Cmd{Name: Docker, Args: []string{"exec", t.container, "sh", "-c", `command -v "$1"`, "sh", name}, Stdout: io.Discard})
	if t.found == nil {
		t.found = map[string]error{}
	}
	t.found[name] = err
	return err
}

// ready tells why programs cannot run in the container.
func (t *tools) ready() error {
	if t.container == "" {
		return nil
	}
	if t.run.Look(Docker) != nil {
		return errors.New("docker is not installed; see docs.docker.com/engine/install")
	}
	ctx, cancel := context.WithTimeout(context.Background(), lookTime)
	defer cancel()
	var out strings.Builder
	if err := t.run.Run(ctx, runner.Cmd{Name: Docker, Args: []string{"container", "inspect", "--format", "{{.State.Running}}", t.container}, Stdout: &out}); err != nil {
		return err
	}
	if strings.TrimSpace(out.String()) != "true" {
		return fmt.Errorf("container %s is not running", t.container)
	}
	return nil
}

func (t *tools) Run(ctx context.Context, c runner.Cmd) error {
	if t.container == "" {
		return t.run.Run(ctx, c)
	}
	args := []string{"exec", "-i"}
	for _, e := range c.Env {
		// Only the name: docker takes the value from its own environment, so it is in no argument.
		name, _, _ := strings.Cut(e, "=")
		args = append(args, "-e", name)
	}
	program := c.Name
	c.Name, c.Args = Docker, append(append(args, t.container, c.Name), c.Args...)
	err := t.run.Run(ctx, c)
	var exit *runner.ExitError
	if errors.As(err, &exit) {
		return &runner.ExitError{Name: program + " in container " + t.container, Code: exit.Code, Stderr: exit.Stderr}
	}
	return err
}

// RunWithFile gives the program a private file with this text, as its first argument after the flag.
func (t *tools) RunWithFile(ctx context.Context, c runner.Cmd, flag, text string) error {
	if t.container != "" {
		script := "tool=$1; flag=$2; shift 2; exec \"$tool\" \"$flag/dev/fd/3\" \"$@\" 3<<SNAPBACK_END\n$SNAPBACK_FILE\nSNAPBACK_END\n"
		c.Args = append([]string{"-c", script, "sh", c.Name, flag}, c.Args...)
		c.Name, c.Env = "sh", append(c.Env, "SNAPBACK_FILE="+text)
		return t.Run(ctx, c)
	}
	f, err := os.CreateTemp(t.tempDir, ".snapback-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(text)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	c.Args = append([]string{flag + f.Name()}, c.Args...)
	return t.run.Run(ctx, c)
}

// Container is a running container that looks like a database server. User and Password are what its settings name.
type Container struct {
	Name, Image, Type string
	User, Password    string
}

var imageKinds = []struct {
	kind string
	name *regexp.Regexp
}{
	{"mariadb", regexp.MustCompile(`mariadb`)},
	{"mysql", regexp.MustCompile(`mysql|percona`)},
	{"postgresql", regexp.MustCompile(`postgres|postgis|timescale|pgvector`)},
	{"mongodb", regexp.MustCompile(`mongo`)},
	{"redis", regexp.MustCompile(`redis|valkey`)},
}

// notServers are tools for a database whose image names it too.
var notServers = regexp.MustCompile(`express|admin|exporter|commander|insight|backup|proxy|sentinel|bouncer|pgpool|router|operator|agent`)

func imageKind(image string) string {
	image, _, _ = strings.Cut(image, "@")
	if slash := strings.LastIndex(image, "/"); strings.LastIndex(image, ":") > slash {
		image = image[:strings.LastIndex(image, ":")]
	}
	if notServers.MatchString(image) {
		return ""
	}
	// The last part says most: "bitnami/redis", but also "supabase/postgres".
	parts := strings.Split(image, "/")
	for _, text := range []string{parts[len(parts)-1], image} {
		for _, k := range imageKinds {
			if k.name.MatchString(text) {
				return k.kind
			}
		}
	}
	return ""
}

// Containers lists the running containers of databases that Snapback can back up.
func Containers(ctx context.Context, r runner.Runner) ([]Container, error) {
	if r.Look(Docker) != nil {
		return nil, nil
	}
	var ids, out strings.Builder
	if err := r.Run(ctx, runner.Cmd{Name: Docker, Args: []string{"ps", "--quiet", "--no-trunc"}, Stdout: &ids}); err != nil {
		return nil, err
	}
	if len(strings.Fields(ids.String())) == 0 {
		return nil, nil
	}
	if err := r.Run(ctx, runner.Cmd{Name: Docker, Args: append([]string{"container", "inspect"}, strings.Fields(ids.String())...), Stdout: &out}); err != nil {
		return nil, err
	}
	var all []struct {
		Name   string
		Config struct {
			Image string
			Env   []string
			Cmd   []string
		}
	}
	if err := json.Unmarshal([]byte(out.String()), &all); err != nil {
		return nil, fmt.Errorf("docker gave an unexpected answer: %w", err)
	}
	var found []Container
	for _, c := range all {
		kind := imageKind(c.Config.Image)
		if kind == "" {
			continue
		}
		env := map[string]string{}
		for _, e := range c.Config.Env {
			name, value, _ := strings.Cut(e, "=")
			env[name] = value
		}
		f := Container{Name: strings.TrimPrefix(c.Name, "/"), Image: c.Config.Image, Type: kind}
		f.User, f.Password = account(kind, env, c.Config.Cmd)
		found = append(found, f)
	}
	return found, nil
}

func account(kind string, env map[string]string, command []string) (user, password string) {
	first := func(names ...string) string {
		for _, n := range names {
			if env[n] != "" {
				return env[n]
			}
		}
		return ""
	}
	switch kind {
	case "mysql", "mariadb":
		if p := first("MARIADB_ROOT_PASSWORD", "MYSQL_ROOT_PASSWORD"); p != "" {
			return "root", p
		}
		return first("MARIADB_USER", "MYSQL_USER"), first("MARIADB_PASSWORD", "MYSQL_PASSWORD")
	case "postgresql":
		if user = first("POSTGRES_USER", "POSTGRESQL_USERNAME"); user == "" {
			user = "postgres"
		}
		return user, first("POSTGRES_PASSWORD", "POSTGRESQL_PASSWORD")
	case "mongodb":
		return first("MONGO_INITDB_ROOT_USERNAME", "MONGODB_ROOT_USER"), first("MONGO_INITDB_ROOT_PASSWORD", "MONGODB_ROOT_PASSWORD")
	}
	for i, arg := range command {
		if arg == "--requirepass" && i+1 < len(command) {
			return "", command[i+1]
		}
	}
	return "", first("REDIS_PASSWORD", "VALKEY_PASSWORD")
}
