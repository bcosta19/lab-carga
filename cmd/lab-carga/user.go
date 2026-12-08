package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/bcosta19/lab-carga/internal/auth"
	"github.com/bcosta19/lab-carga/internal/database"
	"golang.org/x/term"
)

const userUsage = "uso: lab-carga usuario criar|listar|senha|remover"

func runUser(root string, args []string) error {
	if len(args) == 0 {
		return errors.New(userUsage)
	}
	command := args[0]
	fs := flag.NewFlagSet("usuario "+command, flag.ContinueOnError)
	var login, name *string
	var admin, passwordStdin *bool
	switch command {
	case "criar":
		login = fs.String("login", "", "login do usuário")
		name = fs.String("nome", "", "nome do usuário")
		admin = fs.Bool("admin", false, "criar administrador")
		passwordStdin = fs.Bool("senha-stdin", false, "ler senha da entrada padrão")
	case "senha":
		login = fs.String("login", "", "login do usuário")
		passwordStdin = fs.Bool("senha-stdin", false, "ler senha da entrada padrão")
	case "remover":
		login = fs.String("login", "", "login do usuário")
	case "listar":
	default:
		return errors.New(userUsage)
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || (login != nil && strings.TrimSpace(*login) == "") || (name != nil && strings.TrimSpace(*name) == "") {
		return errors.New("argumentos obrigatórios ausentes ou argumentos inesperados")
	}

	b, err := database.Open(root)
	if err != nil {
		return err
	}
	defer b.Close()
	s := auth.New(b.DB)
	switch command {
	case "criar":
		password, err := readUserPassword(*passwordStdin)
		if err != nil {
			return err
		}
		role := "dev"
		if *admin {
			role = "admin"
		}
		_, err = s.CreateUser(*login, *name, password, role)
		return err
	case "listar":
		users, err := s.ListUsers()
		if err != nil {
			return err
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tLOGIN\tNOME\tPAPEL\tATIVO")
		for _, user := range users {
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%t\n", user.ID, user.Login, user.Name, user.Role, user.Active)
		}
		return w.Flush()
	case "senha", "remover":
		user, err := s.UserByLogin(*login)
		if err != nil {
			return err
		}
		if command == "remover" {
			return s.DeleteUser(user.ID)
		}
		password, err := readUserPassword(*passwordStdin)
		if err != nil {
			return err
		}
		return s.SetPassword(user.ID, password)
	}
	return nil
}

func readUserPassword(stdin bool) (string, error) {
	if !stdin {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			return "", errors.New("entrada não é terminal; use --senha-stdin")
		}
		fmt.Fprint(os.Stderr, "Senha: ")
		password, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return "", fmt.Errorf("ler senha: %w", err)
		}
		return string(password), nil
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("ler senha: %w", err)
	}
	return strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"), nil
}
