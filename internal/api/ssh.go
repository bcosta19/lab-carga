package api

import (
	"context"
	"fmt"
	"log"
	"net"
	"path/filepath"

	"github.com/bcosta19/lab-carga/internal/lab"
	"github.com/bcosta19/lab-carga/internal/sshserver"
	"github.com/bcosta19/lab-carga/internal/system"
	"github.com/bcosta19/lab-carga/internal/tui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/ssh"
)

func startSSH(ctx context.Context, address, panelAddress string, l *lab.Lab, monitor *system.Monitor) (func(), error) {
	server, err := sshserver.New(address, filepath.Join(l.Root, "dados"), l.DB, func(session ssh.Session) {
		pty, resizes, ok := session.Pty()
		if !ok {
			fmt.Fprintln(session, "É necessário um terminal interativo (ssh -t).")
			return
		}
		model := tui.New(tui.LocalSource{Monitor: monitor, Lab: l, HealthURL: "http://" + panelAddress + "/api/saude"})
		defer model.Close()
		program := tea.NewProgram(model, tea.WithContext(session.Context()), tea.WithInput(session), tea.WithOutput(session), tea.WithAltScreen())
		done := make(chan struct{})
		go func() {
			program.Send(tea.WindowSizeMsg{Width: pty.Window.Width, Height: pty.Window.Height})
			for {
				select {
				case win, open := <-resizes:
					if !open {
						return
					}
					program.Send(tea.WindowSizeMsg{Width: win.Width, Height: win.Height})
				case <-done:
					return
				}
			}
		}()
		if _, err := program.Run(); err != nil && session.Context().Err() == nil {
			log.Printf("monitor SSH: %v", err)
		}
		close(done)
	})
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, err
	}
	go func() {
		if err := server.Serve(listener); err != nil && ctx.Err() == nil {
			log.Printf("servidor SSH encerrado: %v", err)
		}
	}()
	return func() { server.Close() }, nil
}
