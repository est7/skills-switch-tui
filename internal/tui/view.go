package tui

import (
	"fmt"
	"image/color"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/est7/skills-switch-tui/internal/catalog"
	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/hooks"
	"github.com/est7/skills-switch-tui/internal/i18n"
	"github.com/est7/skills-switch-tui/internal/mcp"
	"github.com/est7/skills-switch-tui/internal/plugin"
	"github.com/est7/skills-switch-tui/internal/projection"
	"github.com/est7/skills-switch-tui/internal/systemprompt"
	"github.com/est7/skills-switch-tui/internal/userresource"
)

const (
	clientColumnWidth     = 9
	sourceKindColumnWidth = 9
)

func (m Model) View() tea.View {
	var body string
	switch {
	case m.active != nil:
		body = m.renderModalRegion(m.renderFormCard())
	case m.pendingDelete != nil:
		body = m.renderModalRegion(m.renderConfirmCard())
	case m.pendingAdopt != nil:
		body = m.renderModalRegion(m.renderAdoptConfirmCard())
	case m.showErrorPanel:
		body = m.renderModalRegion(m.renderErrorPanel())
	case m.discovering:
		body = m.renderDiscoverTable() + "\n" + m.renderDiscoverDetail()
	default:
		body = m.renderTable() + "\n" + m.renderDetail()
	}
	sections := []string{m.renderHeader(), body, m.renderFooter()}
	canvas := lipgloss.NewStyle().
		Width(m.width).
		Height(m.height).
		Background(m.styles.canvas).
		Foreground(m.styles.title.GetForeground()).
		Padding(1, m.horizontalPadding())
	content := canvas.Render(strings.Join(sections, "\n"))
	view := tea.NewView(paintCanvasBackground(content, m.styles.canvas))
	view.BackgroundColor = m.styles.canvas
	view.ForegroundColor = m.styles.title.GetForeground()
	view.AltScreen = true
	view.WindowTitle = "skills-switch · " + filepath.Base(m.project)
	return view
}

func (m Model) renderHeader() string {
	scopeLabel := i18n.ProjectLabel
	scopePath := m.project
	if m.tabUsesUserHome() {
		scopeLabel = i18n.UserLabel
		scopePath = m.userHome
	}
	brand := m.styles.brandMark.Render("◆") + " " + m.styles.title.Render("skills-switch")
	if m.contentWidth() >= 72 {
		brand += "  " + m.styles.subtitle.Render(m.translator.Text(i18n.ProductSubtitle))
	}
	brand = alignEdges(brand, m.renderLanguageSelector(), m.contentWidth())
	scopeWidth := max(12, m.contentWidth()-lipgloss.Width(m.translator.Text(scopeLabel))-5)
	scope := m.styles.badge.Render(strings.ToUpper(m.translator.Text(scopeLabel))) + "  " + m.styles.subtle.Render(truncate(scopePath, scopeWidth))
	return strings.Join([]string{brand, scope, m.renderTabs(), m.renderFilterLine()}, "\n")
}

// renderTabs keeps the active resource visible on narrow terminals. It shows
// as many neighboring tabs as fit and uses edge markers instead of relying on
// the final canvas clip, which otherwise hides both context and navigation.
func (m Model) renderTabs() string {
	rendered := make([]string, len(tabDescriptors))
	widths := make([]int, len(tabDescriptors))
	active := 0
	for index, descriptor := range tabDescriptors {
		style := m.styles.tab
		if descriptor.tab == m.tab {
			active = index
			style = m.styles.activeTab
		}
		label := fmt.Sprintf("%s  %d", m.tabLabel(descriptor.tab), m.tabCount(descriptor.tab))
		rendered[index] = style.Render(label)
		widths[index] = lipgloss.Width(rendered[index])
	}
	if lipgloss.Width(strings.Join(rendered, " ")) <= m.contentWidth() {
		return strings.Join(rendered, " ")
	}

	bestStart, bestEnd := active, active+1
	bestCount := 1
	bestBalance := len(tabDescriptors)
	for start := 0; start <= active; start++ {
		for end := active + 1; end <= len(tabDescriptors); end++ {
			width := end - start - 1
			for index := start; index < end; index++ {
				width += widths[index]
			}
			if start > 0 {
				width += 2
			}
			if end < len(tabDescriptors) {
				width += 2
			}
			count := end - start
			balance := (active - start) - (end - active - 1)
			if balance < 0 {
				balance = -balance
			}
			if width <= m.contentWidth() && (count > bestCount || count == bestCount && balance < bestBalance) {
				bestStart, bestEnd = start, end
				bestCount, bestBalance = count, balance
			}
		}
	}
	visible := make([]string, 0, bestCount+2)
	if bestStart > 0 {
		visible = append(visible, m.styles.subtle.Render("‹"))
	}
	visible = append(visible, rendered[bestStart:bestEnd]...)
	if bestEnd < len(rendered) {
		visible = append(visible, m.styles.subtle.Render("›"))
	}
	return strings.Join(visible, " ")
}

func (m Model) renderFilterLine() string {
	filters := make([]string, 0, int(filterArchive)+1)
	lastFilter := filterIssues
	if m.tab == tabSkills {
		lastFilter = filterArchive
	}
	for candidate := filterAll; candidate <= lastFilter; candidate++ {
		style := m.styles.filter
		if candidate == m.filter {
			style = m.styles.activeFilter
		}
		filters = append(filters, style.Render(m.filterLabel(candidate)))
	}
	filterLine := m.styles.scopeLabel.Render("VIEW") + "  " + strings.Join(filters, " ")
	if m.tab == tabSkills {
		sourceStyle := m.styles.filter
		tagStyle := m.styles.filter
		if m.showingTagGroups() {
			tagStyle = m.styles.activeFilter
		} else {
			sourceStyle = m.styles.activeFilter
		}
		groupToggle := m.styles.scopeLabel.Render("BY") + "  " +
			sourceStyle.Render(m.translator.Text(i18n.GroupBySourceLabel)) + " " +
			tagStyle.Render(m.translator.Text(i18n.GroupByTagLabel))
		if lipgloss.Width(filterLine)+3+lipgloss.Width(groupToggle) <= m.contentWidth() {
			filterLine += "   " + groupToggle
		} else {
			filterLine += "\n" + groupToggle
		}
	}
	if m.searching || m.search.Value() != "" {
		search := m.search
		lastLine := filterLine
		if idx := strings.LastIndex(filterLine, "\n"); idx >= 0 {
			lastLine = filterLine[idx+1:]
		}
		available := m.contentWidth() - lipgloss.Width(lastLine) - 2
		if available >= 12 {
			search.SetWidth(min(48, available))
			filterLine += "  " + search.View()
		} else {
			search.SetWidth(min(48, m.contentWidth()))
			filterLine += "\n" + search.View()
		}
	}
	return filterLine
}

func (m Model) renderTable() string {
	if m.showingHookBundles() {
		return m.styles.panel.Width(m.contentWidth()).Render(m.renderHookBundleTable())
	}
	if isUserResourceTab(m.tab) {
		return m.styles.panel.Width(m.contentWidth()).Render(m.renderUserResourceTable())
	}
	var content string
	switch m.tab {
	case tabMCP:
		content = m.renderMCPTable()
	case tabSystemPrompts:
		content = m.renderPromptTable()
	case tabPlugins:
		content = m.renderPluginTable()
	default:
		content = m.renderSkillsTable()
	}
	return m.styles.panel.Width(m.contentWidth()).Render(content)
}

func (m Model) renderUserResourceTable() string {
	resources := m.userResources()
	byID := make(map[string]userresource.Resource, len(resources))
	labels := make([]string, len(resources))
	for index, resource := range resources {
		labels[index] = resource.ID
		byID[resource.ID] = resource
	}
	return m.renderResourceTable(labels, func(name string, clientID catalog.Client) (string, lipgloss.Style) {
		state, err := m.userResourceState(byID[name], clientID)
		if err != nil {
			return "!", m.styles.issue
		}
		switch state {
		case userresource.StateEnabled:
			return "●", m.styles.enabled
		case userresource.StateDisabled:
			return "○", m.styles.disabled
		case userresource.StateIncompatible:
			return "·", m.styles.incompatible
		case userresource.StateBroken:
			return "×", m.styles.issue
		default:
			return "!", m.styles.issue
		}
	})
}

func (m Model) renderHookBundleTable() string {
	if m.hookBundlesErr != nil && len(m.hookBundles) == 0 {
		clientStart, clientEnd := m.visibleClientRange()
		visibleClientCount := clientEnd - clientStart
		tableWidth := m.tableWidth()
		labelWidth := max(16, tableWidth-2-clientColumnWidth*visibleClientCount)
		header := m.styles.tableHeader.Width(tableWidth).Render(
			"  " + lipgloss.NewStyle().Width(labelWidth).Background(m.styles.tableHeader.GetBackground()).Render(m.translator.Text(i18n.HooksBundleHeader)) + m.renderClientHeaders(clientStart, clientEnd),
		)
		message := truncate(m.translator.Text(i18n.HookBundlesLoadFailed)+": "+strings.ReplaceAll(m.hookBundlesErr.Error(), "\n", "; "), max(16, tableWidth-4))
		return header + "\n" + m.styles.issue.Padding(1, 2).Render(message)
	}
	bundles := m.filteredHookBundles()
	labels := make([]string, len(bundles))
	for index, bundle := range bundles {
		labels[index] = bundle.ID
	}
	return m.renderResourceTableWithHeader(m.translator.Text(i18n.HooksBundleHeader), labels, func(name string, clientID catalog.Client) (string, lipgloss.Style) {
		state, err := m.hookBundleState(name, clientID)
		if err != nil {
			return "!", m.styles.issue
		}
		switch state {
		case hooks.BundleEnabled:
			return "●", m.styles.enabled
		case hooks.BundleDisabled:
			return "○", m.styles.disabled
		case hooks.BundleIncompatible:
			return "·", m.styles.incompatible
		default:
			return "!", m.styles.issue
		}
	})
}

func (m Model) renderSkillsTable() string {
	clientStart, clientEnd := m.visibleClientRange()
	visibleClientCount := clientEnd - clientStart
	tableWidth := m.tableWidth()
	labelWidth := max(16, tableWidth-2-clientColumnWidth*visibleClientCount)
	header := m.styles.tableHeader.Width(tableWidth).Render(
		"  " + lipgloss.NewStyle().Width(labelWidth).Background(m.styles.tableHeader.GetBackground()).Render(m.renderSkillHeader()) + m.renderClientHeaders(clientStart, clientEnd),
	)
	rows := m.rows()
	if len(rows) == 0 {
		return header + "\n" + m.styles.subtle.Padding(1, 2).Render(m.translator.Text(i18n.NoSkillsMatch))
	}
	start := min(m.offset, len(rows)-1)
	end := min(len(rows), start+m.visibleRowCount())
	lines := []string{header}
	for index := start; index < end; index++ {
		lines = append(lines, m.renderRow(rows[index], index == m.cursor, labelWidth, clientStart, clientEnd, tableWidth))
	}
	if start > 0 || end < len(rows) {
		lines = append(lines, m.renderScrollHint(start, end, len(rows), tableWidth))
	}
	return strings.Join(lines, "\n")
}

func (m Model) renderDiscoverTable() string {
	tableWidth := m.tableWidth()
	innerWidth := tableWidth - 2
	clientWidth := min(10, max(7, innerWidth/5))
	scopeWidth := min(9, max(7, innerWidth/5))
	nameWidth := min(24, max(8, (innerWidth-clientWidth-scopeWidth)/3))
	pathWidth := max(1, innerWidth-clientWidth-scopeWidth-nameWidth)
	headerStyle := lipgloss.NewStyle().Background(m.styles.tableHeader.GetBackground()).Foreground(m.styles.tableHeader.GetForeground()).Bold(true)
	header := "  " +
		headerStyle.Width(clientWidth).Render(m.translator.Text(i18n.DiscoverClientHeader)) +
		headerStyle.Width(scopeWidth).Render(m.translator.Text(i18n.DiscoverScopeHeader)) +
		headerStyle.Width(nameWidth).Render(m.translator.Text(i18n.DiscoverNameHeader)) +
		headerStyle.Width(pathWidth).Render(m.translator.Text(i18n.DiscoverPathHeader))
	lines := []string{m.styles.accent.Render(m.translator.Text(i18n.DiscoverTitle)), header}
	if len(m.discoveries) == 0 {
		lines = append(lines, m.styles.subtle.Padding(1, 2).Render(m.translator.Text(i18n.NothingUnmanaged)))
		return m.styles.panel.Width(m.contentWidth()).Render(strings.Join(lines, "\n"))
	}
	start := min(m.offset, len(m.discoveries)-1)
	end := min(len(m.discoveries), start+m.visibleRowCount())
	for index := start; index < end; index++ {
		item := m.discoveries[index]
		selected := index == m.cursor
		rowBackground := m.styles.canvas
		if selected {
			rowBackground = m.styles.selected.GetBackground()
		}
		cursor := "  "
		if selected {
			cursor = m.styles.accent.Background(rowBackground).Render("▌ ")
		}
		cell := lipgloss.NewStyle().Background(rowBackground)
		line := cursor +
			cell.Width(clientWidth).Render(truncate(string(item.Client), clientWidth-1)) +
			cell.Width(scopeWidth).Render(truncate(string(item.Scope), scopeWidth-1)) +
			cell.Width(nameWidth).Render(truncate(item.Name, nameWidth-1)) +
			m.styles.subtle.Background(rowBackground).Width(pathWidth).Render(truncate(item.Path, pathWidth-1))
		if selected {
			line = m.styles.selected.Width(tableWidth).Render(line)
		}
		lines = append(lines, line)
	}
	if start > 0 || end < len(m.discoveries) {
		lines = append(lines, m.renderScrollHint(start, end, len(m.discoveries), tableWidth))
	}
	return m.styles.panel.Width(m.contentWidth()).Render(strings.Join(lines, "\n"))
}

func (m Model) renderDiscoverDetail() string {
	if len(m.discoveries) == 0 || m.cursor < 0 || m.cursor >= len(m.discoveries) {
		return m.styles.detail.Width(m.contentWidth()).Render(m.translator.Text(i18n.DiscoverHint))
	}
	item := m.discoveries[m.cursor]
	lines := []string{
		m.styles.accent.Render(item.Name) + "  " + m.styles.subtle.Render(string(item.Client)+" · "+string(item.Scope)),
		m.styles.subtle.Render(truncate(item.Path, m.detailTextWidth())),
		m.styles.subtle.Render(m.translator.Text(i18n.DiscoverHint)),
	}
	return m.styles.detail.Width(m.contentWidth()).Render(strings.Join(lines, "\n"))
}

func (m Model) renderPluginTable() string {
	if m.pluginsErr != nil && len(m.plugins) == 0 {
		clientStart, clientEnd := m.visibleClientRange()
		visibleClientCount := clientEnd - clientStart
		tableWidth := m.tableWidth()
		labelWidth := max(16, tableWidth-2-clientColumnWidth*visibleClientCount)
		header := m.styles.tableHeader.Width(tableWidth).Render(
			"  " + lipgloss.NewStyle().Width(labelWidth).Background(m.styles.tableHeader.GetBackground()).Render(m.translator.Text(i18n.PluginHeader)) + m.renderClientHeaders(clientStart, clientEnd),
		)
		message := truncate(m.translator.Text(i18n.PluginLoadFailed)+": "+strings.ReplaceAll(m.pluginsErr.Error(), "\n", "; "), max(16, tableWidth-4))
		return header + "\n" + m.styles.issue.Padding(1, 2).Render(message)
	}
	items := m.filteredPlugins()
	labels := make([]string, len(items))
	for index, item := range items {
		labels[index] = item.ID
	}
	return m.renderResourceTableWithHeader(m.translator.Text(i18n.PluginHeader), labels, func(name string, clientID catalog.Client) (string, lipgloss.Style) {
		summary, err := m.pluginSummary(name, clientID)
		if err != nil {
			return "!", m.styles.issue
		}
		switch summary.State {
		case plugin.StateEnabled:
			return "●", m.styles.enabled
		case plugin.StateDisabled:
			return "○", m.styles.disabled
		case plugin.StatePartial:
			return fmt.Sprintf("%d/%d", summary.Enabled, summary.Applicable), m.styles.issue
		case plugin.StateStale:
			return "↻", m.styles.issue
		case plugin.StateBroken:
			return "×", m.styles.issue
		case plugin.StateConflict:
			return "!", m.styles.issue
		case plugin.StateIncompatible:
			return "·", m.styles.incompatible
		default:
			return "!", m.styles.issue
		}
	})
}

func (m Model) renderMCPTable() string {
	names := m.mcpNames()
	return m.renderResourceTable(names, func(name string, clientID catalog.Client) (string, lipgloss.Style) {
		state, err := m.mcpState(name, clientID)
		if err != nil {
			return "!", m.styles.issue
		}
		switch state {
		case mcp.StateEnabled:
			return "●", m.styles.enabled
		case mcp.StateGlobal:
			return "G", m.styles.enabled
		case mcp.StateDisabled:
			return "○", m.styles.disabled
		case mcp.StateIncompatible:
			return "·", m.styles.incompatible
		case mcp.StateConflict, mcp.StateDuplicate:
			return "!", m.styles.issue
		default:
			return "!", m.styles.issue
		}
	})
}

func (m Model) renderPromptTable() string {
	groups := m.promptGroups()
	labels := make([]string, len(groups))
	byID := make(map[string]systemPromptRow, len(groups))
	for index, group := range groups {
		labels[index] = group.ID
		byID[group.ID] = systemPromptRow{client: group.Client, state: m.promptState(group)}
	}
	return m.renderResourceTable(labels, func(name string, clientID catalog.Client) (string, lipgloss.Style) {
		row := byID[name]
		if row.client != clientID {
			return "·", m.styles.incompatible
		}
		switch row.state {
		case "enabled":
			return "●", m.styles.enabled
		case "disabled":
			return "○", m.styles.disabled
		case "partial":
			return "~", m.styles.issue
		case "stale":
			return "↻", m.styles.issue
		default:
			return "!", m.styles.issue
		}
	})
}

type systemPromptRow struct {
	client catalog.Client
	state  string
}

func (m Model) promptState(group systemprompt.Group) string {
	state, err := m.systemPromptState(group)
	if err != nil {
		return "error"
	}
	return string(state)
}

func (m Model) renderResourceTable(labels []string, cell func(string, catalog.Client) (string, lipgloss.Style)) string {
	return m.renderResourceTableWithHeader(m.translator.Text(i18n.ResourceHeader), labels, cell)
}

func (m Model) renderResourceTableWithHeader(headerLabel string, labels []string, cell func(string, catalog.Client) (string, lipgloss.Style)) string {
	clientStart, clientEnd := m.visibleClientRange()
	visibleClientCount := clientEnd - clientStart
	tableWidth := m.tableWidth()
	labelWidth := max(16, tableWidth-2-clientColumnWidth*visibleClientCount)
	header := m.styles.tableHeader.Width(tableWidth).Render(
		"  " + lipgloss.NewStyle().Width(labelWidth).Background(m.styles.tableHeader.GetBackground()).Render(headerLabel) + m.renderClientHeaders(clientStart, clientEnd),
	)
	if len(labels) == 0 {
		return header + "\n" + m.styles.subtle.Padding(1, 2).Render(m.translator.Text(i18n.NoResourcesMatch))
	}
	start := min(m.offset, len(labels)-1)
	end := min(len(labels), start+m.visibleRowCount())
	lines := []string{header}
	clients := m.clientsForTab()
	for index := start; index < end; index++ {
		selected := index == m.cursor
		rowBackground := m.styles.canvas
		if selected {
			rowBackground = m.styles.selected.GetBackground()
		}
		cursor := "  "
		if selected {
			cursor = m.styles.accent.Background(rowBackground).Render("▌ ")
		}
		label := lipgloss.NewStyle().Width(labelWidth).MaxWidth(labelWidth).Background(rowBackground).Render(
			m.styles.child.Background(rowBackground).Render(labels[index]),
		)
		var cells strings.Builder
		for clientIndex := clientStart; clientIndex < clientEnd; clientIndex++ {
			value, style := cell(labels[index], clients[clientIndex])
			style = style.Background(rowBackground)
			if selected && clientIndex == m.clientIndex {
				style = m.styles.selectedCell
			}
			cells.WriteString(style.Width(clientColumnWidth).Align(lipgloss.Center).Render(value))
		}
		line := cursor + label + cells.String()
		if selected {
			line = m.styles.selected.Width(tableWidth).Render(line)
		}
		lines = append(lines, line)
	}
	if start > 0 || end < len(labels) {
		lines = append(lines, m.renderScrollHint(start, end, len(labels), tableWidth))
	}
	return strings.Join(lines, "\n")
}

func (m Model) renderScrollHint(start, end, total, width int) string {
	parts := make([]string, 0, 2)
	if start > 0 {
		parts = append(parts, m.translator.Text(i18n.RowsAbove, start))
	}
	if end < total {
		parts = append(parts, m.translator.Text(i18n.MoreRows, total-end))
	}
	return m.styles.subtle.Width(width - 1).Align(lipgloss.Right).Render(strings.Join(parts, "  ·  "))
}

func (m Model) renderClientHeaders(start, end int) string {
	var builder strings.Builder
	clients := m.clientsForTab()
	for index := start; index < end; index++ {
		client := clients[index]
		style := m.styles.tableHeader
		if index == m.clientIndex {
			style = m.styles.activeColumn
		}
		label := truncate(strings.ToUpper(string(client)), clientColumnWidth-2)
		if index == start && start > 0 {
			label = "‹" + label
		}
		if index == end-1 && end < len(clients) {
			label += "›"
		}
		builder.WriteString(style.Width(clientColumnWidth).Align(lipgloss.Center).Render(label))
	}
	return builder.String()
}

func (m Model) renderRow(item row, selected bool, labelWidth, clientStart, clientEnd, tableWidth int) string {
	rowBackground := m.styles.canvas
	if selected {
		rowBackground = m.styles.selected.GetBackground()
	}
	cursor := "  "
	if selected {
		cursor = m.styles.accent.Background(rowBackground).Render("▌ ")
	}
	var label string
	switch item.kind {
	case sourceRow:
		source := m.catalog.Sources[item.sourceIndex]
		disclosure := "▸"
		if m.expanded[source.ID] || strings.TrimSpace(m.search.Value()) != "" {
			disclosure = "▾"
		}
		kind := m.styles.scopeLabel.Background(rowBackground).Width(sourceKindColumnWidth).Render(sourceKindLabel(source))
		nameWidth := max(1, labelWidth-sourceKindColumnWidth-2)
		name := truncate(sourceDisplayName(source), nameWidth)
		label = kind + m.styles.group.Background(rowBackground).Render(disclosure+" "+name)
	case tagRow:
		disclosure := "▸"
		if m.expanded[tagExpandKey(item)] || strings.TrimSpace(m.search.Value()) != "" {
			disclosure = "▾"
		}
		badgeText := "TAG"
		title := fmt.Sprintf("#%s (%d)", item.tagName, len(m.tagGroupSkills(item)))
		desc := ""
		if item.untagged {
			badgeText = "·"
			title = fmt.Sprintf("(%s) (%d)", m.translator.Text(i18n.UntaggedGroupLabel), len(m.tagGroupSkills(item)))
		} else if tag, ok := m.catalog.Tag(item.tagName); ok {
			desc = tag.Description
		}
		kind := m.styles.scopeLabel.Background(rowBackground).Width(sourceKindColumnWidth).Render(badgeText)
		titleWidth := lipgloss.Width(title)
		avail := max(1, labelWidth-sourceKindColumnWidth-2)
		if desc != "" && avail > titleWidth+6 {
			descWidth := avail - titleWidth - 2
			label = kind +
				m.styles.group.Background(rowBackground).Render(disclosure+" "+title) +
				m.styles.subtle.Background(rowBackground).Render("  "+truncate(desc, descWidth))
		} else {
			label = kind + m.styles.group.Background(rowBackground).Render(disclosure+" "+truncate(title, avail))
		}
	default:
		source := m.catalog.Sources[item.sourceIndex]
		skill := source.Skills[item.skillIndex]
		secondary := skill.Description
		if m.showingTagGroups() {
			secondary = sourceDisplayName(source)
			if skill.Description != "" {
				secondary += " · " + skill.Description
			}
		} else if len(skill.Tags) > 0 {
			tagChips := formatHashTags(skill.Tags)
			if secondary != "" {
				secondary = tagChips + "  " + secondary
			} else {
				secondary = tagChips
			}
		}
		descriptionWidth := max(0, labelWidth-sourceKindColumnWidth-len([]rune(skill.Name))-6)
		description := truncate(secondary, descriptionWidth)
		label = strings.Repeat(" ", sourceKindColumnWidth) +
			m.styles.child.Background(rowBackground).Render("  "+skill.Name) +
			m.styles.subtle.Background(rowBackground).Render("  "+description)
	}
	label = lipgloss.NewStyle().Width(labelWidth).MaxWidth(labelWidth).Background(rowBackground).Render(label)

	var cells strings.Builder
	clients := m.clientsForTab()
	for clientIndex := clientStart; clientIndex < clientEnd; clientIndex++ {
		client := clients[clientIndex]
		value, style := m.cell(item, client)
		style = style.Background(rowBackground)
		if selected && clientIndex == m.clientIndex {
			style = m.styles.selectedCell
		}
		cells.WriteString(style.Width(clientColumnWidth).Align(lipgloss.Center).Render(value))
	}
	line := cursor + label + cells.String()
	if selected {
		return m.styles.selected.Width(tableWidth).Render(line)
	}
	return line
}

func formatHashTags(tags []string) string {
	parts := make([]string, len(tags))
	for index, tag := range tags {
		parts[index] = "#" + tag
	}
	return strings.Join(parts, " ")
}

func (m Model) renderSkillHeader() string {
	if m.showingTagGroups() {
		col := lipgloss.NewStyle().Width(sourceKindColumnWidth).Render(strings.ToUpper(m.translator.Text(i18n.TagHeader)))
		return col + m.translator.Text(i18n.TagSkillHeader)
	}
	source := lipgloss.NewStyle().Width(sourceKindColumnWidth).Render(strings.ToUpper(m.translator.Text(i18n.SourceHeader)))
	return source + m.translator.Text(i18n.SourceSkillHeader)
}

func (m Model) renderLanguageSelector() string {
	english := m.styles.filter
	chinese := m.styles.filter
	if m.translator.Language() == i18n.Chinese {
		chinese = m.styles.activeFilter
	} else {
		english = m.styles.activeFilter
	}
	return english.Render("EN") + " " + chinese.Render("中")
}

func sourceKindLabel(source catalog.Source) string {
	if source.IsDiscoveryFailed() {
		return "FAILED"
	}
	if source.IsArchived() {
		return "ARCHIVE"
	}
	if source.IsVendor() {
		return "REMOTE"
	}
	return "LOCAL"
}

func sourceDisplayName(source catalog.Source) string {
	for _, prefix := range []string{"local-", "vendor-", "archived-"} {
		if display, ok := strings.CutPrefix(source.ID, prefix); ok {
			return display
		}
	}
	return source.ID
}

func alignEdges(left, right string, width int) string {
	spacing := width - lipgloss.Width(left) - lipgloss.Width(right)
	if spacing < 1 {
		return left
	}
	return left + strings.Repeat(" ", spacing) + right
}

func (m Model) visibleClientRange() (int, int) {
	clients := m.clientsForTab()
	if len(clients) == 0 {
		return 0, 0
	}
	innerWidth := m.tableWidth()
	capacity := max(1, (innerWidth-2-16)/clientColumnWidth)
	capacity = min(capacity, len(clients))
	start := m.clientIndex - capacity/2
	start = max(0, min(start, len(clients)-capacity))
	return start, start + capacity
}

func (m Model) cell(item row, client catalog.Client) (string, lipgloss.Style) {
	if item.kind == skillRow {
		source := m.catalog.Sources[item.sourceIndex]
		return m.stateCell(source.Skills[item.skillIndex], client)
	}
	var skills []catalog.Skill
	if item.kind == tagRow {
		skills = m.tagGroupSkills(item)
	} else {
		skills = m.catalog.Sources[item.sourceIndex].Skills
	}
	compatible := 0
	enabled := 0
	global := 0
	hasStale := false
	for _, skill := range skills {
		state, err := m.skillState(skill, client)
		if err != nil || state == projection.StateConflict || state == projection.StateBroken || state == projection.StateIncompatibleEnabled || state == projection.StateDuplicate {
			return "!", m.styles.issue
		}
		if state == projection.StateStale {
			hasStale = true
		}
		if !skill.Supports(client) {
			continue
		}
		compatible++
		if state == projection.StateEnabled || state == projection.StateGlobal {
			enabled++
		}
		if state == projection.StateGlobal {
			global++
		}
	}
	if hasStale {
		return "↻", m.styles.issue
	}
	if compatible == 0 {
		return "·", m.styles.incompatible
	}
	value := fmt.Sprintf("%d/%d", enabled, compatible)
	if global > 0 {
		value = "G " + value
	}
	if enabled == compatible {
		return value, m.styles.enabled
	}
	return value, m.styles.disabled
}

func (m Model) stateCell(skill catalog.Skill, client catalog.Client) (string, lipgloss.Style) {
	state, err := m.skillState(skill, client)
	if err != nil {
		return "!", m.styles.issue
	}
	switch state {
	case projection.StateEnabled:
		return "●", m.styles.enabled
	case projection.StateGlobal:
		return "G", m.styles.enabled
	case projection.StateDisabled:
		return "○", m.styles.disabled
	case projection.StateIncompatible:
		return "·", m.styles.incompatible
	case projection.StateStale:
		return "↻", m.styles.issue
	case projection.StateIncompatibleEnabled, projection.StateConflict, projection.StateDuplicate:
		return "!", m.styles.issue
	case projection.StateBroken:
		return "×", m.styles.issue
	default:
		return "?", m.styles.issue
	}
}

func (m Model) renderDetail() string {
	if m.showingHookBundles() {
		return m.renderHookBundleDetail()
	}
	if isUserResourceTab(m.tab) {
		return m.renderUserResourceDetail()
	}
	switch m.tab {
	case tabMCP:
		return m.renderMCPDetail()
	case tabSystemPrompts:
		return m.renderPromptDetail()
	case tabPlugins:
		return m.renderPluginDetail()
	}
	selected, ok := m.selectedRow()
	if !ok {
		return m.styles.detail.Width(m.contentWidth()).Render(m.translator.Text(i18n.NoSelection))
	}
	if selected.kind == tagRow {
		lines := make([]string, 0, 3)
		skills := m.tagGroupSkills(selected)
		if selected.untagged {
			title := "(" + m.translator.Text(i18n.UntaggedGroupLabel) + ")"
			meta := m.translator.Text(i18n.TagGroupMeta, len(skills), 0)
			lines = append(lines, m.styles.accent.Render(title)+"  "+m.styles.subtle.Render(meta))
		} else if tag, ok := m.catalog.Tag(selected.tagName); ok {
			meta := m.translator.Text(i18n.TagGroupMeta, len(skills), len(tag.Sources))
			lines = append(lines, m.styles.accent.Render("#"+tag.Name)+"  "+m.styles.subtle.Render(meta))
			if tag.Description != "" {
				lines = append(lines, truncate(tag.Description, m.detailTextWidth()))
			}
			if len(tag.Sources) > 0 {
				lines = append(lines, m.styles.subtle.Render(truncate(m.translator.Text(i18n.TagSourcesLabel, strings.Join(tag.Sources, ", ")), m.detailTextWidth())))
			}
		}
		return m.styles.detail.Width(m.contentWidth()).Render(strings.Join(lines, "\n"))
	}
	source := m.catalog.Sources[selected.sourceIndex]
	lines := make([]string, 0, 4)
	if selected.kind == sourceRow {
		kind := m.translator.Text(i18n.LocalSource)
		if source.IsVendor() {
			kind = m.translator.Text(i18n.VendorBranch, source.Branch)
			if source.IsCheckoutMissing() {
				kind += " · " + m.translator.Text(i18n.SourceCheckoutMissing)
			}
			if source.DiscoveryStrategy != "" {
				kind += " · " + m.translator.Text(i18n.DiscoveryLabel, source.DiscoveryStrategy)
			}
		}
		if source.IsArchived() {
			kind = m.translator.Text(i18n.ArchiveReference)
		}
		if source.IsDiscoveryFailed() {
			kind += " · " + m.translator.Text(i18n.SourceDiscoveryFailed)
		}
		lines = append(lines, m.styles.accent.Render(source.ID)+"  "+m.styles.subtle.Render(kind))
		lines = append(lines, m.styles.subtle.Render(truncate(source.Path, m.detailTextWidth())))
		if len(source.Tags) > 0 {
			lines = append(lines, m.styles.subtle.Render(truncate(m.translator.Text(i18n.TagsLabel, formatHashTags(source.Tags)), m.detailTextWidth())))
		}
		if source.AvailabilityDetail != "" {
			lines = append(lines, m.styles.subtle.Render(truncate(source.AvailabilityDetail, m.detailTextWidth())))
		}
	} else {
		skill := source.Skills[selected.skillIndex]
		lines = append(lines, m.styles.accent.Render(skill.Name)+"  "+m.styles.subtle.Render(skill.ID))
		lines = append(lines, truncate(skill.Description, m.detailTextWidth()))
		targets := make([]string, 0, len(m.clientsForTab()))
		for _, client := range m.clientsForTab() {
			if skill.Supports(client) {
				targets = append(targets, string(client))
			}
		}
		compatibility := m.translator.Text(i18n.TargetsLabel, strings.Join(targets, ", "))
		if len(skill.Tags) > 0 {
			compatibility += " · " + m.translator.Text(i18n.TagsLabel, formatHashTags(skill.Tags))
		}
		if skill.CompatibilityReason != "" {
			compatibility += " · " + skill.CompatibilityReason
		}
		if skill.MetadataIssue != "" {
			compatibility += " · " + m.translator.Text(i18n.MetadataIssueLabel) + ": " + skill.MetadataIssue
		}
		lines = append(lines, m.styles.subtle.Render(compatibility))
	}
	return m.styles.detail.Width(m.contentWidth()).Render(strings.Join(lines, "\n"))
}

func (m Model) renderUserResourceDetail() string {
	resources := m.userResources()
	if len(resources) == 0 || m.cursor >= len(resources) {
		return m.styles.detail.Width(m.contentWidth()).Render(m.translator.Text(i18n.NoSelection))
	}
	resource := resources[m.cursor]
	lines := []string{
		m.styles.accent.Render(resource.ID) + "  " + m.styles.subtle.Render(resource.Scope),
		m.styles.subtle.Render(truncate(resource.SourcePath, m.detailTextWidth())),
	}
	return m.styles.detail.Width(m.contentWidth()).Render(strings.Join(lines, "\n"))
}

func (m Model) renderHookBundleDetail() string {
	bundles := m.filteredHookBundles()
	if len(bundles) == 0 || m.cursor < 0 || m.cursor >= len(bundles) {
		return m.styles.detail.Width(m.contentWidth()).Render(m.translator.Text(i18n.NoSelection))
	}
	bundle := bundles[m.cursor]
	headline := m.styles.accent.Render(bundle.ID)
	if bundle.Description != "" {
		headline += "  " + m.styles.subtle.Render(truncate(bundle.Description, max(12, m.detailTextWidth()-len([]rune(bundle.ID))-2)))
	}
	handlers := make([]string, 0, len(bundle.Handlers))
	for _, handler := range bundle.Handlers {
		handlers = append(handlers, handler.ID)
	}
	targets := make([]string, 0, len(m.clientsForTab()))
	for _, clientID := range m.clientsForTab() {
		if def, ok := m.catalog.Clients.Definition(clientID); ok && bundle.Supports(def.UserHooksAdapter) {
			targets = append(targets, string(clientID))
		}
	}
	meta := m.translator.Text(i18n.HookBundleHandlersLabel, strings.Join(handlers, ", "))
	if len(targets) > 0 {
		meta += " · " + m.translator.Text(i18n.TargetsLabel, strings.Join(targets, ", "))
	}
	lines := []string{
		headline,
		m.styles.subtle.Render(truncate(meta, m.detailTextWidth())),
		m.styles.subtle.Render(truncate(bundle.Dir, m.detailTextWidth())),
	}
	return m.styles.detail.Width(m.contentWidth()).Render(strings.Join(lines, "\n"))
}

// renderModalRegion centers a dialog card over the vertical space the table and
// detail pane normally occupy, so header and footer stay pinned and the overall
// canvas height is unchanged whether or not a dialog is open.
func (m Model) renderModalRegion(card string) string {
	// The region fills exactly the rows the table and detail pane would occupy:
	// canvas vertical padding (2) + the two newline joins (2) + header + footer.
	// On a terminal too short to hold the card, the max() keeps the card intact
	// and the fixed-height canvas clips the footer rather than the dialog.
	overhead := 4 + lipgloss.Height(m.renderHeader()) + lipgloss.Height(m.renderFooter())
	height := max(lipgloss.Height(card), m.height-overhead)
	backdrop := lipgloss.NewStyle().Background(m.styles.canvas)
	return lipgloss.Place(
		m.contentWidth(), height,
		lipgloss.Center, lipgloss.Center,
		card,
		lipgloss.WithWhitespaceStyle(backdrop),
	)
}

// modalWidth is the outer width of a dialog card; modalInnerWidth is its content
// width (minus the rounded border and horizontal padding) and is what bound huh
// forms are sized to so their lines never overflow the card border.
func (m Model) modalWidth() int {
	return min(m.contentWidth()-4, max(56, m.contentWidth()*2/3))
}

func (m Model) modalInnerWidth() int {
	return m.modalWidth() - 6
}

func (m Model) modalCard(content string) string {
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(m.styles.accent.GetForeground()).
		Background(m.styles.canvas).
		Padding(0, 2).
		Width(m.modalInnerWidth()).
		Render(content)
}

func (m Model) renderConfirmCard() string {
	plan := m.pendingDelete
	var body string
	switch plan.kind {
	case deleteLocalSkill:
		body = m.translator.Text(i18n.DeleteConfirmSkill, plan.label)
	case deleteMCPServer:
		body = m.translator.Text(i18n.DeleteConfirmMCP, plan.label)
	default:
		body = m.translator.Text(i18n.DeleteConfirmSource, plan.label, len(plan.skills))
	}
	lines := []string{
		m.styles.error.Render(m.translator.Text(i18n.DeleteConfirmTitle)),
		"",
		truncate(body, max(12, m.modalInnerWidth())),
		m.styles.subtle.Render(m.translator.Text(i18n.DeleteConfirmHint)),
	}
	return m.modalCard(strings.Join(lines, "\n"))
}

func (m Model) renderAdoptConfirmCard() string {
	plan := m.pendingAdopt
	lines := []string{
		m.styles.accent.Render(m.translator.Text(i18n.AdoptConfirmTitle)),
		"",
		ansi.Wrap(m.translator.Text(i18n.AdoptConfirmPrompt, plan.skill.Path, plan.targetID), max(12, m.modalInnerWidth()), ""),
		m.styles.subtle.Render(m.translator.Text(i18n.AdoptConfirmHint)),
	}
	return m.modalCard(strings.Join(lines, "\n"))
}

func (m Model) errorPanelItems() []string {
	var items []string
	if m.err != nil {
		errItems := joinedErrorItems(m.err)
		if len(errItems) > 10 {
			errItems = errItems[len(errItems)-10:]
		}
		items = append(items, errItems...)
	}
	// Notices (such as Codex index-shift approvals and cleanup warnings) are
	// never head-truncated; the panel pages/scrolls them so every shift stays visible.
	items = append(items, m.notices...)
	return items
}

func (m Model) errorPanelTextWidth() int {
	// modalCard applies RoundedBorder (2 cols) and horizontal Padding(0, 2) (4 cols)
	// inside modalInnerWidth(), so lines wider than modalInnerWidth()-6 double-wrap.
	return max(12, m.modalInnerWidth()-6)
}

func (m Model) errorPanelBodyLines() []string {
	width := m.errorPanelTextWidth()
	items := m.errorPanelItems()
	lines := make([]string, 0, len(items))
	for index, item := range items {
		item = strings.ReplaceAll(item, "\n", "; ")
		wrapped := ansi.Wrap(fmt.Sprintf("%d. %s", index+1, item), width, "")
		lines = append(lines, strings.Split(wrapped, "\n")...)
	}
	return lines
}

func (m Model) errorPanelBodyCapacity() int {
	// Reserve header + footer + canvas vertical padding/joins (4) + modal
	// border (2) + title/blank (2) + blank/hint (2) + optional scroll hint (1).
	overhead := 4 + lipgloss.Height(m.renderHeader()) + lipgloss.Height(m.renderFooter()) + 7
	return max(3, m.height-overhead)
}

func (m Model) renderErrorPanel() string {
	var title string
	if m.err != nil {
		title = m.styles.error.Render(m.translator.Text(i18n.ErrorPanelTitle))
	} else {
		title = m.styles.accent.Render(m.translator.Text(i18n.NoticePanelTitle))
	}
	body := m.errorPanelBodyLines()
	width := m.errorPanelTextWidth()
	lines := []string{title, ""}
	capacity := m.errorPanelBodyCapacity()
	if len(body) > capacity {
		maxOffset := len(body) - capacity
		start := max(0, min(m.errorPanelOffset, maxOffset))
		end := start + capacity
		lines = append(lines, body[start:end]...)
		lines = append(lines, m.renderScrollHint(start, end, len(body), width))
	} else {
		lines = append(lines, body...)
	}
	lines = append(lines, "", m.styles.subtle.Render(m.translator.Text(i18n.ErrorPanelHint)))
	return m.modalCard(strings.Join(lines, "\n"))
}

func joinedErrorItems(err error) []string {
	if err == nil {
		return nil
	}
	if conflictErr, ok := err.(*hooks.ConflictError); ok && len(conflictErr.Conflicts) > 0 {
		items := make([]string, 0, len(conflictErr.Conflicts))
		for _, conflict := range conflictErr.Conflicts {
			where := conflict.Path
			if conflict.Event != "" {
				where += " " + conflict.Event
			}
			if conflict.Position != nil {
				where += fmt.Sprintf("[%d].hooks[%d]", conflict.Position.Group, conflict.Position.Handler)
			}
			items = append(items, fmt.Sprintf("%s on %s: %s: %s", conflict.Bundle, conflict.Client, where, conflict.Reason))
		}
		return items
	}
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return []string{err.Error()}
	}
	items := make([]string, 0, len(joined.Unwrap()))
	for _, child := range joined.Unwrap() {
		items = append(items, joinedErrorItems(child)...)
	}
	return items
}

func (m Model) renderFormCard() string {
	return m.modalCard(m.active.form.View())
}

func (m Model) renderPluginDetail() string {
	items := m.filteredPlugins()
	if len(items) == 0 || m.cursor < 0 || m.cursor >= len(items) {
		return m.styles.detail.Width(m.contentWidth()).Render(m.translator.Text(i18n.NoSelection))
	}
	item := items[m.cursor]
	headline := m.styles.accent.Render(item.ID)
	if item.Description != "" {
		headline += "  " + m.styles.subtle.Render(truncate(item.Description, max(12, m.detailTextWidth()-len([]rune(item.ID))-2)))
	}
	members := make([]string, 0, len(item.Plugin.Members))
	for _, member := range item.Plugin.Members {
		members = append(members, fmt.Sprintf("%s:%s(%s)", member.Kind, member.ID, member.Scope))
	}
	meta := strings.Join(members, ", ")
	if clientID := m.currentClient(); clientID != "" {
		if summary, err := m.pluginSummary(item.ID, clientID); err == nil {
			clientMeta := fmt.Sprintf("%s %d/%d", clientID, summary.Enabled, summary.Applicable)
			if summary.Skipped > 0 {
				clientMeta += fmt.Sprintf(" (%d skipped)", summary.Skipped)
			}
			meta = clientMeta + " · " + meta
		}
	}
	lines := []string{
		headline,
		m.styles.subtle.Render(truncate(meta, m.detailTextWidth())),
		m.styles.subtle.Render(truncate(item.Path, m.detailTextWidth())),
	}
	return m.styles.detail.Width(m.contentWidth()).Render(strings.Join(lines, "\n"))
}

func (m Model) renderMCPDetail() string {
	names := m.mcpNames()
	if len(names) == 0 || m.cursor >= len(names) {
		return m.styles.detail.Width(m.contentWidth()).Render(m.translator.Text(i18n.NoSelection))
	}
	server, _ := m.mcpCatalog.Server(names[m.cursor])
	endpoint := server.Command
	if server.URL != "" {
		endpoint = server.URL
	}
	lines := []string{
		m.styles.accent.Render(server.Name) + "  " + m.styles.subtle.Render(string(server.Transport)+" · "+string(m.mcpScope)),
		m.styles.subtle.Render(truncate(endpoint, m.detailTextWidth())),
	}
	if clientID := m.currentClient(); clientID != "" {
		if targetPath, _, err := m.mcpManager.TargetFile(clientID, m.mcpScope); err == nil {
			lines = append(lines, m.styles.subtle.Render(truncate(targetPath, m.detailTextWidth())))
		}
	}
	return m.styles.detail.Width(m.contentWidth()).Render(strings.Join(lines, "\n"))
}

func (m Model) renderPromptDetail() string {
	groups := m.promptGroups()
	if len(groups) == 0 || m.cursor >= len(groups) {
		return m.styles.detail.Width(m.contentWidth()).Render(m.translator.Text(i18n.NoSelection))
	}
	group := groups[m.cursor]
	lines := []string{
		m.styles.accent.Render(group.ID) + "  " + m.styles.subtle.Render(string(group.Client)+" · "+string(group.Mode)),
		m.styles.subtle.Render(truncate(m.translator.Text(i18n.PromptFileSummary, len(group.Files), group.Path), m.detailTextWidth())),
	}
	if group.Mode == client.PromptConcat {
		lines = append(lines, m.styles.subtle.Render(truncate(m.promptMgr.GeneratedPath(group), m.detailTextWidth())))
	}
	return m.styles.detail.Width(m.contentWidth()).Render(strings.Join(lines, "\n"))
}

func (m Model) tabLabel(tab resourceTab) string {
	return m.translator.Text(describeTab(tab).label)
}

func (m Model) filterLabel(filter filterMode) string {
	switch filter {
	case filterAll:
		return m.translator.Text(i18n.FilterAll)
	case filterEnabled:
		return m.translator.Text(i18n.FilterEnabled)
	case filterIssues:
		return m.translator.Text(i18n.FilterIssues)
	case filterArchive:
		return m.translator.Text(i18n.FilterArchive)
	default:
		return filter.String()
	}
}

func (m Model) renderFooter() string {
	barBackground := m.styles.statusBar.GetBackground()
	barStyle := m.styles.statusBar
	statusStyle := m.styles.status.Background(barBackground)
	status := m.status
	icon := m.styles.accent.Background(barBackground).Render("◆")
	gap := lipgloss.NewStyle().Background(barBackground).Render("  ")
	if m.err != nil {
		barStyle = m.styles.dangerBar
		barBackground = barStyle.GetBackground()
		statusStyle = m.styles.error.Background(barBackground)
		status += ": " + strings.ReplaceAll(m.err.Error(), "\n", "; ")
		icon = m.styles.error.Background(barBackground).Render("×")
		gap = lipgloss.NewStyle().Background(barBackground).Render("  ")
	}
	if m.updating || m.deleting {
		icon = m.styles.accent.Background(barBackground).Render(m.spinner.View())
	}
	status = truncate(status, max(8, m.contentWidth()-6))
	statusLine := barStyle.Width(m.contentWidth()).Render(icon + gap + statusStyle.Render(status))
	return statusLine + "\n" + m.help.View(m.keys)
}

func paintCanvasBackground(content string, background color.Color) string {
	if background == nil {
		return content
	}
	backgroundSequence := ansi.Style{}.BackgroundColor(background).String()
	for _, reset := range []string{ansi.ResetStyle, "\x1b[0m", "\x1b[49m"} {
		content = strings.ReplaceAll(content, reset, reset+backgroundSequence)
	}
	return backgroundSequence + content + ansi.ResetStyle
}

func (m Model) tabCount(tab resourceTab) int {
	if tab == tabHooks && m.hookScope == projection.ScopeGlobal {
		return len(m.hookBundles)
	}
	if isUserResourceTab(tab) {
		return len(m.userResourceSets[describeTab(tab).resourceKind].Catalog.Resources)
	}
	switch tab {
	case tabMCP:
		return len(m.mcpCatalog.Servers)
	case tabSystemPrompts:
		return len(m.prompts.Groups)
	case tabPlugins:
		return len(m.plugins)
	default:
		count := 0
		for _, source := range m.catalog.Sources {
			if !source.IsArchived() {
				count += len(source.Skills)
			}
		}
		return count
	}
}

func (m Model) horizontalPadding() int {
	if m.width < 72 {
		return 1
	}
	return 2
}

func (m Model) contentWidth() int {
	return max(40, m.width-2*m.horizontalPadding())
}

func (m Model) tableWidth() int {
	return max(38, m.contentWidth()-2)
}

func (m Model) detailTextWidth() int {
	return max(18, m.contentWidth()-4)
}

func truncate(value string, width int) string {
	if width <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= width {
		return value
	}
	if width == 1 {
		return "…"
	}
	return string(runes[:width-1]) + "…"
}
