package tui

import (
	"charm.land/bubbles/v2/key"
	"github.com/est7/skills-switch-tui/internal/i18n"
)

type keyMap struct {
	Navigate  key.Binding
	Resource  key.Binding
	Client    key.Binding
	Toggle    key.Binding
	ToggleAll key.Binding
	Expand    key.Binding
	Search    key.Binding
	Filter    key.Binding
	GroupMode key.Binding
	EditTags  key.Binding
	Update    key.Binding
	UpdateAll key.Binding
	Build     key.Binding
	Scope     key.Binding
	Delete    key.Binding
	Add       key.Binding
	Discover  key.Binding
	Errors    key.Binding
	Language  key.Binding
	Help      key.Binding
	Quit      key.Binding
}

func defaultKeyMap(translator i18n.Translator) keyMap {
	keys := keyMap{
		Navigate:  key.NewBinding(key.WithKeys("up", "down", "j", "k"), key.WithHelp("↑/↓", translator.Text(i18n.HelpNavigate))),
		Resource:  key.NewBinding(key.WithKeys("tab", "shift+tab"), key.WithHelp("tab", translator.Text(i18n.HelpResource))),
		Client:    key.NewBinding(key.WithKeys("left", "right", "h", "l"), key.WithHelp("←/→", translator.Text(i18n.HelpClient))),
		Toggle:    key.NewBinding(key.WithKeys(" "), key.WithHelp("space", translator.Text(i18n.HelpToggle))),
		ToggleAll: key.NewBinding(key.WithKeys("a"), key.WithHelp("a", translator.Text(i18n.HelpToggleAll))),
		Expand:    key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", translator.Text(i18n.HelpExpand))),
		Search:    key.NewBinding(key.WithKeys("/"), key.WithHelp("/", translator.Text(i18n.HelpSearch))),
		Filter:    key.NewBinding(key.WithKeys("f"), key.WithHelp("f", translator.Text(i18n.HelpFilter))),
		GroupMode: key.NewBinding(key.WithKeys("g"), key.WithHelp("g", translator.Text(i18n.HelpGroupMode))),
		EditTags:  key.NewBinding(key.WithKeys("t"), key.WithHelp("t", translator.Text(i18n.HelpEditTags))),
		Update:    key.NewBinding(key.WithKeys("u"), key.WithHelp("u", translator.Text(i18n.HelpUpdate))),
		UpdateAll: key.NewBinding(key.WithKeys("U"), key.WithHelp("U", translator.Text(i18n.HelpUpdateAll))),
		Build:     key.NewBinding(key.WithKeys("b"), key.WithHelp("b", translator.Text(i18n.HelpBuild))),
		Scope:     key.NewBinding(key.WithKeys("s"), key.WithHelp("s", translator.Text(i18n.HelpScope))),
		Delete:    key.NewBinding(key.WithKeys("d"), key.WithHelp("d", translator.Text(i18n.HelpDelete))),
		Add:       key.NewBinding(key.WithKeys("n"), key.WithHelp("n", translator.Text(i18n.HelpAdd))),
		Discover:  key.NewBinding(key.WithKeys("o"), key.WithHelp("o", translator.Text(i18n.HelpDiscover))),
		Errors:    key.NewBinding(key.WithKeys("e"), key.WithHelp("e", translator.Text(i18n.HelpErrors))),
		Language:  key.NewBinding(key.WithKeys("L"), key.WithHelp("L", translator.Text(i18n.HelpLanguage))),
		Help:      key.NewBinding(key.WithKeys("?"), key.WithHelp("?", translator.Text(i18n.HelpMore))),
		Quit:      key.NewBinding(key.WithKeys("q", "ctrl+c"), key.WithHelp("q", translator.Text(i18n.HelpQuit))),
	}
	keys.Build.SetEnabled(false)
	keys.Scope.SetEnabled(true)
	keys.Discover.SetEnabled(true)
	keys.GroupMode.SetEnabled(true)
	keys.EditTags.SetEnabled(true)
	return keys
}

func (k keyMap) ShortHelp() []key.Binding {
	return []key.Binding{k.Toggle, k.ToggleAll, k.GroupMode, k.EditTags, k.Build, k.Scope, k.Navigate, k.Client, k.Resource, k.Search, k.Help, k.Quit}
}

func (k keyMap) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{k.Navigate, k.Resource, k.Client, k.Toggle, k.ToggleAll, k.Expand},
		{k.Search, k.Filter, k.GroupMode, k.EditTags, k.Update, k.UpdateAll, k.Build, k.Scope, k.Delete, k.Add, k.Discover, k.Errors, k.Language},
		{k.Help, k.Quit},
	}
}
