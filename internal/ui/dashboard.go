package ui

import (
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
)

type kept struct{}

func firstScreen(u *env) screen { return &dashboard{u: u} }

type dashboard struct{ u *env }

func (d *dashboard) Init() tea.Cmd                    { return nil }
func (d *dashboard) Update(tea.Msg) (screen, tea.Cmd) { return d, nil }
func (d *dashboard) View(int, int) string             { return "" }
func (d *dashboard) Title() string                    { return "Snapback" }
func (d *dashboard) Keys() []key.Binding              { return []key.Binding{bind("q", "Quit")} }
func (d *dashboard) Leave() string                    { return "" }
