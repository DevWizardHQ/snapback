package ui

import (
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/DevWizardHQ/snapback/internal/engine"
)

type stub struct{ name string }

func (s stub) Init() tea.Cmd                    { return nil }
func (s stub) Update(tea.Msg) (screen, tea.Cmd) { return s, nil }
func (s stub) View(int, int) string             { return "" }
func (s stub) Title() string                    { return s.name }
func (s stub) Keys() []key.Binding              { return nil }
func (s stub) Leave() string                    { return "" }

func firstScreen(u *env) screen                       { return newDashboard(u) }
func newJobForm(*env, string) screen                  { return stub{"job form"} }
func newProof(*env, string) screen                    { return stub{"proof"} }
func newExport(*env) screen                           { return stub{"export"} }
func newImport(*env) screen                           { return stub{"import"} }
func newLogs(*env) screen                             { return stub{"logs"} }
func newServer(*env) screen                           { return stub{"server"} }
func newJob(*env, engine.Location) screen             { return stub{"job"} }
func newRestore(*env, engine.Location, string) screen { return stub{"restore"} }
func newPrune(*env, string) screen                    { return stub{"prune"} }
