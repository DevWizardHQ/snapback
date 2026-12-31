package ui

import (
	"context"
	"errors"
	"slices"
	"strings"

	"charm.land/huh/v2"

	"github.com/DevWizardHQ/snapback/internal/dbdump"
)

var kindNames = map[string]string{"mysql": "MySQL", "mariadb": "MariaDB", "postgresql": "PostgreSQL", "mongodb": "MongoDB", "redis": "Redis or Valkey", "sqlite": "SQLite"}

// dbKind is the answer to what kind of server a database is on: a type, or a container.
type dbKind struct {
	Answer, Name string // the list's own values
	Type         string
	Container    string
	Client       string              // what this server needs to reach it
	tests        bool                // only servers that can take a test database
	found        *[]dbdump.Container // a pointer, so that looking does not count as a change of the form
}

func (k *dbKind) set(kind, container string) {
	k.Type, k.Container, k.Name = kind, container, container
	k.Answer, k.Client = kind, kind
	if container != "" {
		k.Answer, k.Client = dbdump.Docker, dbdump.Docker
	}
	if k.found == nil {
		k.found = &[]dbdump.Container{}
	}
}

func (k *dbKind) page(u *env, skip func() bool) page {
	return page{title: "Database", skip: skip, busy: "Looking for containers…", fields: one(func() huh.Field {
		var options []huh.Option[string]
		for _, kind := range []string{"mysql", "mariadb", "postgresql", "mongodb", "redis", "sqlite"} {
			if !k.tests || kind != "redis" && kind != "sqlite" {
				options = append(options, huh.NewOption(kindNames[kind], kind))
			}
		}
		if k.Container != "" || u.m.HasDocker() {
			options = append(options, huh.NewOption("One in a Docker container", dbdump.Docker))
		}
		return pick("What kind of database?", "", &k.Answer, options...)
	}), check: func() job {
		answer, now, tests := k.Answer, dbdump.Container{Name: k.Container, Type: k.Type}, k.tests
		return func(ctx context.Context) (func(), error) {
			if answer != dbdump.Docker {
				return func() { k.set(answer, "") }, nil
			}
			all, err := u.m.Containers(ctx)
			if tests {
				all = slices.DeleteFunc(all, func(c dbdump.Container) bool { return c.Type == "redis" })
			}
			if now.Name != "" && !slices.ContainsFunc(all, func(c dbdump.Container) bool { return c.Name == now.Name }) {
				all, err = append(all, now), nil
			}
			if err == nil && len(all) == 0 {
				err = errors.New("no container of a database is running")
			}
			return func() { *k.found = all }, err
		}
	}}
}

// containerPage follows page. took is called when a container was chosen that was not chosen before.
func (k *dbKind) containerPage(skip func() bool, took func(dbdump.Container)) page {
	return page{title: "Database", skip: func() bool { return skip() || k.Answer != dbdump.Docker }, fields: one(func() huh.Field {
		var options []huh.Option[string]
		for _, c := range *k.found {
			options = append(options, huh.NewOption(clean(c.Name)+": "+kindNames[c.Type], c.Name))
		}
		return pick("Which container?", "", &k.Name, options...)
	}), check: func() job {
		return func(context.Context) (func(), error) {
			return func() {
				for _, c := range *k.found {
					if c.Name == k.Name && c.Name != k.Container {
						k.set(c.Type, c.Name)
						took(c)
					}
				}
			}, nil
		}
	}}
}

func (k *dbKind) is(kinds ...string) bool { return slices.Contains(kinds, k.Type) }

func (k *dbKind) fields(host, port, user, password *string, about string) []huh.Field {
	if k.is("sqlite") {
		return []huh.Field{huh.NewNote().Title("SQLite databases are written as files on this server.").Next(true).NextLabel("Go on")}
	}
	who := input("User", "", user, required("the user"))
	if k.is("mongodb", "redis") {
		who = input("User", "empty when there is none", user, nil)
	}
	login := []huh.Field{who, secret("Password", about, password, nil)}
	if k.Container != "" {
		return login
	}
	where := "or the full path of a socket"
	if k.is("mongodb") {
		where = "a socket, or a whole address: mongodb+srv://…"
	}
	return append([]huh.Field{
		input("Host", where, host, required("the host")),
		input("Port", "empty means the usual one", port, number(true, 65535)),
	}, login...)
}

func (k *dbKind) info() string {
	if k.Container == "" {
		return ""
	}
	return "In container " + clean(k.Container) + ". The user and password come from its own settings when they are there."
}

// conn is the connection from the answers of fields.
func (k *dbKind) conn(host, port, user, password string) dbdump.Conn {
	c := dbdump.Conn{Type: k.Type, Container: k.Container, User: strings.TrimSpace(user), Password: password}
	switch {
	case k.is("sqlite"):
		return dbdump.Conn{Type: k.Type}
	case k.Container == "":
		c.Port = toInt(port)
		c.Host, c.Socket = hostOrSocket(host)
	}
	return c
}

func fullPath(s string) error {
	if s != "" && !strings.HasPrefix(s, "/") {
		return errors.New("the full path starts with /")
	}
	return nil
}
