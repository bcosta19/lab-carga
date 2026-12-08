package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/bcosta19/lab-carga/internal/tui"
	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/term"
)

func top(ctx context.Context, root, address string) error {
	source := tui.RemoteSource{Client: &http.Client{}}
	if address == "" {
		data, err := os.ReadFile(filepath.Join(root, "dados", "interno.json"))
		if err != nil {
			return fmt.Errorf("painel local indisponível: %w", err)
		}
		var internal struct {
			Address string `json:"endereco"`
			Token   string `json:"token"`
		}
		if err := json.Unmarshal(data, &internal); err != nil {
			return err
		}
		if internal.Address == "" || internal.Token == "" {
			return errors.New("credencial interna inválida")
		}
		source.URL = strings.TrimRight(internal.Address, "/") + "/api/interno/aovivo"
		source.HealthURL = strings.TrimRight(internal.Address, "/") + "/api/saude"
		source.Header = http.Header{"Authorization": []string{"Bearer " + internal.Token}}
	} else {
		u, err := url.Parse(address)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return errors.New("endereço remoto inválido: use http://host:porta ou https://host:porta")
		}
		base := strings.TrimRight(address, "/")
		jar, err := cookiejar.New(nil)
		if err != nil {
			return err
		}
		source.Client.Jar = jar
		fmt.Fprint(os.Stderr, "Login: ")
		login, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil {
			return err
		}
		fmt.Fprint(os.Stderr, "Senha: ")
		password, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return fmt.Errorf("não foi possível ler a senha: %w", err)
		}
		body, err := json.Marshal(map[string]string{"login": strings.TrimSpace(login), "senha": string(password)})
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/auth/entrar", bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := source.Client.Do(req)
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("autenticação recusada: %s", resp.Status)
		}
		source.URL = base + "/api/aovivo"
		source.HealthURL = base + "/api/saude"
	}
	model := tui.New(source)
	defer model.Close()
	_, err := tea.NewProgram(model, tea.WithContext(ctx), tea.WithAltScreen()).Run()
	return err
}
