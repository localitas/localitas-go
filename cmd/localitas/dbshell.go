package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/formatters"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
	client "github.com/localitas/localitas-go"
	"golang.org/x/term"
)

const dbshellUsage = `Usage: localitas dbshell [<database>]

An interactive SQL shell, like psql or mysql, for a person at a terminal. For
scripts and pipes use localitas sql.

A statement runs when Enter follows its ';'. \? lists the commands: \l, \c,
\dt, \d, \x, \timing, \i, \o, \e, \pset format, \q. BEGIN ... COMMIT sends the
writes in between as one atomic request. History is kept in
~/.localitas/sql_history.
`

// dbshellCommand runs `localitas dbshell` and exits with its code.
func dbshellCommand(args []string) {
	os.Exit(dbshellMain(args, os.Stdin, os.Stdout, os.Stderr, func() (*client.Client, error) {
		return coreClient(configPath)
	}))
}

// dbshellMain runs the shell on the terminal stdin and stdout are, and
// refuses (exit 2) when stdin is not one: a program wants localitas sql.
func dbshellMain(args []string, stdin *os.File, stdout, stderr io.Writer, connect func() (*client.Client, error)) int {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Fprint(stdout, dbshellUsage)
		return exitOK
	}
	if len(args) > 1 || (len(args) == 1 && strings.HasPrefix(args[0], "-")) {
		fmt.Fprint(stderr, dbshellUsage)
		return exitUsage
	}
	if !term.IsTerminal(int(stdin.Fd())) {
		fmt.Fprintln(stderr, "localitas dbshell is interactive and needs a terminal; for scripts and pipes use: localitas sql <database> [SQL...]")
		return exitUsage
	}
	c, err := connect()
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return exitUnreachable
	}
	sess := &session{c: c, format: formatTable}
	greeting := `localitas dbshell: \? for help, \q to quit.`
	if len(args) == 1 {
		db, err := resolveDatabase(context.Background(), c, args[0])
		if err != nil {
			greeting += "\nERROR: " + errorMessage(err)
		} else {
			sess.db = db
			greeting += fmt.Sprintf("\nYou are connected to database %q (%s).", db.Name, db.ID)
		}
	}
	m := newShellModel(sess, loadHistory(historyPath()), greeting)
	_, err = tea.NewProgram(m, tea.WithInput(stdin), tea.WithOutput(stdout)).Run()
	sess.setOutput("", &shellOut{s: sess})
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return exitSQLError
	}
	return exitOK
}

// The messages the shell's commands answer with.
type (
	runDoneMsg struct {
		reply  shellReply
		prompt promptState
	}
	schemaMsg struct {
		info schemaInfo
		err  error
	}
	editDoneMsg struct {
		path string
		err  error
	}
	pagerDoneMsg struct{ err error }
)

// shellModel is dbshell's screen: the statement being typed (a bubbles
// textarea, highlighted with chroma), a menu of completions (a bubbles
// list), a history search (a bubbles textinput) and a spinner while a
// statement runs. Results are printed above it, into the terminal's
// scrollback; only the prompt area is redrawn.
type shellModel struct {
	sess     *session
	hist     *history
	greeting string

	input  textarea.Model
	spin   spinner.Model
	menu   list.Model
	menuOn bool
	// menuStart is the column of the word the menu completes.
	menuStart int

	search    textinput.Model
	searching bool
	found     int

	busy   bool
	cancel context.CancelFunc
	prompt promptState
	schema *schemaInfo
	// completing is a Tab waiting for the schema.
	completing bool
	// pending are keys typed while a statement ran or a Tab waited for
	// the schema, replayed in order once it is done.
	pending []tea.KeyPressMsg
	// paused is $PAGER or $EDITOR running on the terminal.
	paused bool
	height int
}

func newShellModel(sess *session, hist *history, greeting string) shellModel {
	in := textarea.New()
	in.Prompt = ""
	in.ShowLineNumbers = false
	in.CharLimit = 0
	in.MaxHeight = 0
	in.MaxWidth = 0
	in.SetWidth(1 << 16)
	in.SetHeight(1)
	in.DynamicHeight = true
	in.SetVirtualCursor(false)
	in.Focus()

	search := textinput.New()
	search.Prompt = "(reverse-i-search)`"
	search.Focus()

	menu := list.New(nil, candDelegate{}, 40, 1)
	menu.SetShowTitle(false)
	menu.SetShowStatusBar(false)
	menu.SetFilteringEnabled(false)
	menu.SetShowHelp(false)
	menu.SetShowPagination(false)
	menu.InfiniteScrolling = true

	return shellModel{
		sess:     sess,
		hist:     hist,
		greeting: greeting,
		input:    in,
		spin:     spinner.New(spinner.WithSpinner(spinner.Dot)),
		menu:     menu,
		search:   search,
		found:    -1,
		prompt:   sess.prompt(),
	}
}

func (m shellModel) Init() tea.Cmd {
	return tea.Println(m.greeting)
}

func (m shellModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.height = msg.Height
		m.menu.SetWidth(msg.Width)
		return m, nil
	case spinner.TickMsg:
		if !m.busy {
			return m, nil
		}
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd
	case runDoneMsg:
		m, cmd := m.done(msg)
		return m.replay(cmd)
	case schemaMsg:
		m.completing = false
		if msg.err != nil {
			return m.replay(tea.Println("ERROR: completion: " + errorMessage(msg.err)))
		}
		m.schema = &msg.info
		m, cmd := m.complete()
		return m.replay(cmd)
	case editDoneMsg:
		m.paused = false
		data, err := os.ReadFile(msg.path)
		os.Remove(msg.path)
		switch {
		case msg.err != nil:
			return m.replay(tea.Println("ERROR: editor: " + msg.err.Error()))
		case err != nil:
			return m.replay(tea.Println("ERROR: " + err.Error()))
		}
		m.input.SetValue(strings.TrimRight(string(data), "\n"))
		return m.replay(nil)
	case pagerDoneMsg:
		m.paused = false
		if msg.err != nil {
			return m.replay(tea.Println("ERROR: pager: " + msg.err.Error()))
		}
		return m.replay(nil)
	case tea.PasteMsg:
		if m.busy {
			return m, nil
		}
		var cmd tea.Cmd
		if m.searching {
			m.search, cmd = m.search.Update(msg)
			return m, cmd
		}
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	case tea.KeyPressMsg:
		msg = newlineIsReturn(msg)
		if m.busy && msg.String() == "ctrl+c" {
			if m.cancel != nil {
				m.cancel()
			}
			return m, nil
		}
		if m.busy || m.completing || m.paused {
			m.pending = append(m.pending, msg)
			return m, nil
		}
		return m.key(msg)
	}
	return m, nil
}

// newlineIsReturn reads a newline (ctrl+j) as Return, as Readline's
// accept-line takes "Newline or Return". A line typed while $PAGER or
// $EDITOR had the terminal reaches the shell with a newline for its Return:
// the terminal, back in its normal mode meanwhile, translates carriage
// return to newline on input (termios ICRNL).
func newlineIsReturn(k tea.KeyPressMsg) tea.KeyPressMsg {
	if k.Code == 'j' && k.Mod == tea.ModCtrl {
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	}
	return k
}

// replay handles the keys typed while the shell was busy, after cmd.
func (m shellModel) replay(cmd tea.Cmd) (shellModel, tea.Cmd) {
	cmds := []tea.Cmd{cmd}
	for len(m.pending) > 0 && !m.busy && !m.completing && !m.paused {
		k := m.pending[0]
		m.pending = m.pending[1:]
		var next tea.Cmd
		m, next = m.key(k)
		cmds = append(cmds, next)
	}
	return m, tea.Sequence(cmds...)
}

// key handles a key: in a history search or the completion menu their
// keys; else the editor's.
func (m shellModel) key(k tea.KeyPressMsg) (shellModel, tea.Cmd) {
	s := k.String()
	if m.searching {
		return m.searchKey(k)
	}
	if m.menuOn {
		switch s {
		case "tab", "down", "ctrl+n":
			m.menu.CursorDown()
			return m, nil
		case "shift+tab", "up", "ctrl+p":
			m.menu.CursorUp()
			return m, nil
		case "enter":
			m.menuOn = false
			if item, ok := m.menu.SelectedItem().(candItem); ok {
				m.replaceWord(m.menuStart, m.input.Column(), string(item))
			}
			return m, nil
		case "esc":
			m.menuOn = false
			return m, nil
		}
		m.menuOn = false
	}
	switch s {
	case "ctrl+c":
		m.input.Reset()
		m.hist.pos = len(m.hist.entries)
		return m, nil
	case "ctrl+d":
		if m.input.Value() == "" {
			return m.submit(`\q`, false)
		}
	case "ctrl+r":
		m.searching = true
		m.search.SetValue("")
		m.found = -1
		return m, nil
	case "tab":
		return m.complete()
	case "up", "ctrl+p":
		if m.input.Line() == 0 {
			if entry, ok := m.hist.prev(m.input.Value()); ok {
				m.input.SetValue(entry)
			}
			return m, nil
		}
	case "down", "ctrl+n":
		if m.input.Line() == m.input.LineCount()-1 {
			if entry, ok := m.hist.next(); ok {
				m.input.SetValue(entry)
			}
			return m, nil
		}
	case "enter":
		v := m.input.Value()
		t := strings.TrimSpace(v)
		switch {
		case t == "":
			m.input.Reset()
			return m, tea.Println(m.promptFor(0))
		case strings.HasPrefix(t, `\`), sqlComplete(v), isAlias(t):
			return m.submit(v, true)
		}
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(k)
	return m, cmd
}

// searchKey handles a key in a Ctrl-R search: Ctrl-R again finds an older
// match, Enter puts the match in the editor, Esc leaves the search.
func (m shellModel) searchKey(k tea.KeyPressMsg) (shellModel, tea.Cmd) {
	switch k.String() {
	case "ctrl+r":
		if m.found >= 0 {
			if i, ok := m.hist.search(m.search.Value(), m.found); ok {
				m.found = i
			}
		}
		return m, nil
	case "enter", "tab", "right", "left":
		m.searching = false
		if m.found >= 0 {
			m.input.SetValue(m.hist.entries[m.found])
		}
		return m, nil
	case "esc", "ctrl+g", "ctrl+c":
		m.searching = false
		return m, nil
	}
	var cmd tea.Cmd
	m.search, cmd = m.search.Update(k)
	m.found = -1
	if i, ok := m.hist.search(m.search.Value(), len(m.hist.entries)); ok {
		m.found = i
	}
	return m, cmd
}

// submit runs input in the background, after printing it into the
// scrollback as it was typed when echo is set.
func (m shellModel) submit(input string, echo bool) (shellModel, tea.Cmd) {
	var cmds []tea.Cmd
	if echo {
		cmds = append(cmds, tea.Println(m.echo(input)))
		if err := m.hist.add(input); err != nil {
			cmds = append(cmds, tea.Println("ERROR: history: "+err.Error()))
		}
	}
	m.input.Reset()
	m.busy = true
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	sess := m.sess
	run := func() tea.Msg {
		defer cancel()
		reply := sess.run(ctx, input)
		return runDoneMsg{reply: reply, prompt: sess.prompt()}
	}
	return m, tea.Sequence(append(cmds, tea.Batch(run, m.spin.Tick))...)
}

// done shows what a submitted input gave: into the scrollback, or through
// $PAGER when taller than the terminal.
func (m shellModel) done(msg runDoneMsg) (shellModel, tea.Cmd) {
	m.busy = false
	m.cancel = nil
	m.prompt = msg.prompt
	if msg.reply.schemaChanged {
		m.schema = nil
	}
	var cmds []tea.Cmd
	if text := strings.TrimRight(msg.reply.text, "\n"); text != "" {
		if m.height > 0 && strings.Count(text, "\n")+1 >= m.height-1 {
			cmds = append(cmds, pagerCmd(text))
			m.paused = true
		} else {
			cmds = append(cmds, tea.Println(text))
		}
	}
	if msg.reply.edit != nil {
		cmds = append(cmds, editorCmd(*msg.reply.edit))
		m.paused = true
	}
	if msg.reply.quit {
		cmds = append(cmds, tea.Quit)
	}
	return m, tea.Sequence(cmds...)
}

// complete offers what can replace the word before the cursor: the one
// candidate is put in, several open the menu. The schema is read first if
// it is not known (or changed).
func (m shellModel) complete() (shellModel, tea.Cmd) {
	if m.schema == nil {
		if m.completing {
			return m, nil
		}
		m.completing = true
		c, dbID := m.sess.c, m.sess.db.ID
		return m, func() tea.Msg {
			info, err := loadSchema(context.Background(), c, dbID)
			return schemaMsg{info: info, err: err}
		}
	}
	line := m.currentLine()
	col := min(m.input.Column(), len(line))
	start, cands := completions(line, col, *m.schema)
	switch len(cands) {
	case 0:
		return m, nil
	case 1:
		m.replaceWord(start, col, cands[0])
		return m, nil
	}
	items := make([]list.Item, len(cands))
	for i, c := range cands {
		items[i] = candItem(c)
	}
	m.menu.SetItems(items)
	m.menu.SetHeight(min(len(cands), 8))
	m.menu.Select(0)
	m.menuStart = start
	m.menuOn = true
	return m, nil
}

func (m shellModel) currentLine() []rune {
	lines := strings.Split(m.input.Value(), "\n")
	if row := m.input.Line(); row < len(lines) {
		return []rune(lines[row])
	}
	return nil
}

// replaceWord puts cand in place of the current line's runes start..col
// and the cursor after it.
func (m *shellModel) replaceWord(start, col int, cand string) {
	lines := strings.Split(m.input.Value(), "\n")
	row := m.input.Line()
	if row >= len(lines) {
		return
	}
	line := []rune(lines[row])
	col = min(col, len(line))
	start = min(start, col)
	lines[row] = string(line[:start]) + cand + string(line[col:])
	m.input.SetValue(strings.Join(lines, "\n"))
	m.input.MoveToBegin()
	for i := 0; i < row; i++ {
		m.input.CursorDown()
	}
	m.input.SetCursorColumn(start + len([]rune(cand)))
}

// promptFor is the prompt of the input's line row: name=> on the first,
// name-> after, with a * while a transaction is open, as psql's.
func (m shellModel) promptFor(row int) string {
	mark := "="
	if row > 0 {
		mark = "-"
	}
	if m.prompt.inTx {
		mark += "*"
	}
	return m.prompt.name + mark + "> "
}

// echo is input with its prompts, highlighted, as it stays in the
// scrollback.
func (m shellModel) echo(input string) string {
	lines := highlightSQL(input)
	for i := range lines {
		lines[i] = m.promptFor(i) + lines[i]
	}
	return strings.Join(lines, "\n")
}

func (m shellModel) View() tea.View {
	switch {
	case m.busy:
		return tea.NewView(m.spin.View() + " running (Ctrl-C cancels)")
	case m.searching:
		match := ""
		if m.found >= 0 {
			match = strings.ReplaceAll(m.hist.entries[m.found], "\n", " ")
		}
		return tea.NewView(m.search.View() + "': " + match)
	}
	lines := highlightSQL(m.input.Value())
	for i := range lines {
		lines[i] = m.promptFor(i) + lines[i]
	}
	content := strings.Join(lines, "\n")
	if m.menuOn {
		content += "\n" + m.menu.View()
	}
	v := tea.NewView(content)
	line := m.currentLine()
	col := min(m.input.Column(), len(line))
	row := m.input.Line()
	v.Cursor = tea.NewCursor(lipgloss.Width(m.promptFor(row))+lipgloss.Width(string(line[:col])), row)
	return v
}

// candItem is a completion in the menu.
type candItem string

func (c candItem) FilterValue() string { return string(c) }

// candDelegate draws a completion menu's item, the selected one marked.
type candDelegate struct{}

var menuSelected = lipgloss.NewStyle().Reverse(true)

func (candDelegate) Height() int                             { return 1 }
func (candDelegate) Spacing() int                            { return 0 }
func (candDelegate) Update(_ tea.Msg, _ *list.Model) tea.Cmd { return nil }
func (candDelegate) Render(w io.Writer, m list.Model, index int, item list.Item) {
	c, _ := item.(candItem)
	if index == m.Index() {
		fmt.Fprint(w, menuSelected.Render("> "+string(c)))
		return
	}
	fmt.Fprint(w, "  "+string(c))
}

var (
	sqlLexer     = chroma.Coalesce(lexers.Get("sql"))
	sqlFormatter = formatters.Get("terminal256")
	sqlStyle     = styles.Get("monokai")
)

// highlightSQL is src's lines with chroma's SQL colours, one string per
// line of src.
func highlightSQL(src string) []string {
	lines := strings.Split(src, "\n")
	it, err := sqlLexer.Tokenise(nil, src)
	if err != nil {
		return lines
	}
	tokenLines := chroma.SplitTokensIntoLines(it.Tokens())
	out := make([]string, len(lines))
	for i := range lines {
		out[i] = lines[i]
		if i >= len(tokenLines) {
			continue
		}
		var b strings.Builder
		if sqlFormatter.Format(&b, sqlStyle, chroma.Literator(tokenLines[i]...)) == nil {
			out[i] = strings.ReplaceAll(b.String(), "\n", "")
		}
	}
	return out
}

// pagerCmd shows text through $PAGER (default less -FRX), the shell
// paused until it exits.
func pagerCmd(text string) tea.Cmd {
	pager := os.Getenv("PAGER")
	if strings.TrimSpace(pager) == "" {
		pager = "less -FRX"
	}
	c := exec.Command("sh", "-c", pager)
	c.Stdin = strings.NewReader(text + "\n")
	return tea.ExecProcess(c, func(err error) tea.Msg { return pagerDoneMsg{err: err} })
}

// editorCmd opens text in $VISUAL or $EDITOR (default vi); the edited
// statement comes back into the prompt.
func editorCmd(text string) tea.Cmd {
	f, err := os.CreateTemp("", "dbshell-*.sql")
	if err != nil {
		return func() tea.Msg { return editDoneMsg{err: err} }
	}
	path := f.Name()
	f.WriteString(text + "\n")
	f.Close()
	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		editor = "vi"
	}
	c := exec.Command("sh", "-c", editor+` "$1"`, "sh", path)
	return tea.ExecProcess(c, func(err error) tea.Msg { return editDoneMsg{path: path, err: err} })
}
