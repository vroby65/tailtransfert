package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/atotto/clipboard"
	"github.com/charmbracelet/bubbles/filepicker"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/dustin/go-humanize"
)

type readyMsg struct {
	transfer *transfer
	err      error
}

type finishedMsg struct{ err error }
type clipboardMsg struct{ err error }
type tickMsg struct{}

type model struct {
	ctx      context.Context
	picker   filepicker.Model
	opening  bool
	transfer *transfer
	message  string
	finished bool
	err      error
}

func (m model) Init() tea.Cmd { return m.picker.Init() }

func tick() tea.Cmd {
	return tea.Tick(200*time.Millisecond, func(time.Time) tea.Msg { return tickMsg{} })
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.picker.SetHeight(max(1, msg.Height-8))
	case tea.KeyMsg:
		switch msg.String() {
		case "esc", "ctrl+c", "q":
			return m, tea.Quit
		case "c":
			if m.transfer != nil {
				return m, func() tea.Msg { return clipboardMsg{clipboard.WriteAll(m.transfer.command)} }
			}
		}
	case readyMsg:
		m.opening = false
		if msg.err != nil {
			m.message = msg.err.Error()
			return m, nil
		}
		m.transfer = msg.transfer
		return m, tea.Batch(
			tea.Printf("Comando per il destinatario\n%s", msg.transfer.command),
			func() tea.Msg { <-msg.transfer.done; return finishedMsg{msg.transfer.err} },
			tick(),
		)
	case clipboardMsg:
		m.message = "Comando copiato negli appunti."
		if msg.err != nil {
			m.message = "Appunti non disponibili. Seleziona il comando con il mouse."
		}
		return m, nil
	case tickMsg:
		return m, tick()
	case finishedMsg:
		m.finished, m.err = true, msg.err
		return m, tea.Quit
	}
	if m.opening || m.transfer != nil {
		return m, nil
	}
	var cmd tea.Cmd
	m.picker, cmd = m.picker.Update(msg)
	if selected, path := m.picker.DidSelectFile(msg); selected {
		m.opening, m.message = true, ""
		return m, func() tea.Msg {
			transfer, err := startTransfer(m.ctx, path)
			return readyMsg{transfer, err}
		}
	}
	return m, cmd
}

func (m model) View() string {
	if m.finished {
		return ""
	}
	if m.opening {
		return "Tailtransfert\n\nApro la condivisione Tailcat…\n\nEsc annulla."
	}
	if t := m.transfer; t != nil {
		status, percent := "In attesa del destinatario…", 0
		amount := t.sent.Load()
		if t.size > 0 {
			percent = int(100 * float64(amount) / float64(t.size))
		}
		if t.sending.Load() {
			status = "Trasferimento in corso…"
		}
		select {
		case <-t.delivered:
			status, percent = "File inviato. Chiudo la condivisione…", 100
		default:
		}
		filled := percent / 5
		bar := strings.Repeat("█", filled) + strings.Repeat("░", 20-filled)
		return fmt.Sprintf("\n%q\n%s\n%s %3d%%  ·  %s / %s\n\n[c] Copia comando    [Esc] Annulla\n%s", t.name, status, bar, percent, humanize.IBytes(uint64(amount)), humanize.IBytes(uint64(t.size)), m.message)
	}
	return fmt.Sprintf("Tailtransfert\n\nScegli un file da condividere\n%q\n\n%s\n↑ ↓ Scorri    Invio Apri o scegli    ← Indietro    Esc Esci\n%s", m.picker.CurrentDirectory, m.picker.View(), m.message)
}

func run() error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	picker := filepicker.New()
	picker.ShowPermissions = false
	picker.AutoHeight = false
	picker.SetHeight(12)
	if dir, err := os.Getwd(); err == nil {
		picker.CurrentDirectory = dir
	}
	result, err := tea.NewProgram(model{ctx: ctx, picker: picker}).Run()
	cancel()
	if err != nil {
		if errors.Is(err, tea.ErrProgramKilled) {
			return nil
		}
		return err
	}
	m := result.(model)
	if m.transfer != nil {
		<-m.transfer.done
	}
	if m.finished && m.err == nil {
		fmt.Println("Trasferimento completato. Condivisione chiusa.")
	}
	return m.err
}

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "--help" || os.Args[1] == "-h") {
		fmt.Println("Uso: tailtransfert")
		return
	}
	if len(os.Args) > 1 {
		fmt.Fprintln(os.Stderr, "Uso: tailtransfert")
		os.Exit(2)
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "tailtransfert:", err)
		os.Exit(1)
	}
}
