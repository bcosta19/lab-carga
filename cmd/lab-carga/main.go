// lab-carga: laboratório de testes de carga para aplicações Laravel.
//
// O desenvolvedor envia o .zip da aplicação e os cenários k6 pelo painel, ajusta
// os parâmetros e roda. O laboratório monta um ambiente descartável (nginx +
// PHP-FPM + MySQL/PostgreSQL, ou o Dockerfile do projeto), aplica a carga com o
// k6 em núcleos de CPU separados e entrega um relatório comparado com as metas.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/bcosta19/lab-carga/internal/api"
	"github.com/bcosta19/lab-carga/internal/backup"
	"github.com/bcosta19/lab-carga/internal/diagnostics"
	"github.com/bcosta19/lab-carga/internal/lab"
	"github.com/bcosta19/lab-carga/internal/migration"
	"github.com/bcosta19/lab-carga/internal/network"
	"github.com/bcosta19/lab-carga/internal/update"
	"github.com/bcosta19/lab-carga/internal/version"
)

const usage = `lab-carga: laboratório de testes de carga.

  lab-carga --demo [-endereco 127.0.0.1:8090]
      abre uma demonstração local, com dados descartáveis e testes simulados, sem Docker
  lab-carga painel [-endereco :8090] [-raiz .] [-mdns lab-carga] [-mdns-interface nome] [-tls-cert arq -tls-key arq] [-ssh endereço]
      sobe o painel web e a fila de execuções;
      anuncia o painel na rede local por mDNS como <mdns>.local ("" desliga);
      -mdns-interface anuncia só nessa interface, sem filtrar as virtuais;
      com -tls-cert e -tls-key, o painel fala HTTPS;
      -ssh abre o monitor de terminal por SSH nesse endereço (vazio desliga)
  lab-carga diagnostico [-raiz .]
      verifica se o ambiente está pronto para os testes; sai com erro se faltar algo obrigatório
  lab-carga top [--endereco http://host:8090]
  lab-carga backup [--nome N]
  lab-carga restaurar <arquivo>
  lab-carga importar <arquivo.tar.gz>
      substitui os dados desta máquina pelo estado exportado em outra (Servidor > Migrar);
      o painel precisa estar parado; o banco atual vai para dados/backups e os
      diretórios substituídos para dados/importacao/anterior-<data>
  lab-carga drenar [--prazo 3h]
  lab-carga usuario criar --login L --nome N [--admin] [--senha-stdin]
  lab-carga usuario listar
  lab-carga usuario senha --login L [--senha-stdin]
  lab-carga usuario remover --login L
  lab-carga versao

A raiz é definida por LAB_RAIZ (padrão: diretório atual).`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := execute(ctx, os.Args[1:])
	if errors.Is(err, api.ErrRestart) {
		stop()
		err = restart()
	}
	if errors.Is(err, errUsage) {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "lab-carga:", err)
		os.Exit(1)
	}
}

// restart replaces the process with a new copy of itself, which applies the
// confirmed import or the installed update at startup. Same PID: Docker, systemd, or a terminal see no
// exit. If exec fails, the error exit lets the supervisor start it again.
func restart() error {
	if executable == "" {
		return fmt.Errorf("reiniciar o painel: %w", executableErr)
	}
	log.Print("reiniciando o painel")
	if err := syscall.Exec(executable, os.Args, os.Environ()); err != nil {
		return fmt.Errorf("reiniciar o painel (inicie-o de novo): %w", err)
	}
	return nil
}

// executable is the path of this binary, read at startup: after an update replaces the
// file, the kernel reports the running one as deleted, but the path now holds the new
// version and is what the restart must run.
var executable, executableErr = update.ExecutablePath()

// panelOptions are the flags of the painel command.
type panelOptions struct {
	dir, address, mdnsName, mdnsInterface, ssh string
	cert                                       network.TLS
	demo                                       bool
}

// servePanel runs the panel until it stops. Everything it opens (panel lock, database,
// mDNS) is released when it returns, so a failed update can be rolled back afterwards.
// guard receives the supervision of an update that has just been installed.
func servePanel(ctx context.Context, o panelOptions, guard **update.Guard) error {
	if o.demo {
		return serveDemo(ctx, o.address)
	}
	unlock, err := api.LockPanel(o.dir)
	if err != nil {
		return err
	}
	defer unlock()
	g, err := update.Begin(o.dir, version.Version)
	if err != nil {
		return fmt.Errorf("%w (confira ou remova %s)", err, filepath.Join(o.dir, "dados", "atualizacao", "pendente.json"))
	}
	*guard = g
	if err := g.Doomed(); err != nil {
		return err
	}
	imported, err := migration.ApplyPending(ctx, o.dir)
	if err != nil {
		return err
	}
	l, err := lab.LoadLab(o.dir)
	if err != nil && imported != nil && imported.OK {
		if _, rollbackErr := migration.RollbackPending(o.dir, err); rollbackErr != nil {
			return errors.Join(err, rollbackErr)
		}
		log.Printf("estado importado não inicializou; dados anteriores restaurados: %v", err)
		l, err = lab.LoadLab(o.dir)
	}
	if err != nil {
		return err
	}
	defer l.DB.Close()
	if imported != nil && imported.OK {
		if err := migration.CompletePending(o.dir); err != nil {
			return err
		}
	}
	if o.mdnsName != "" {
		stopMDNS, err := network.Announce(network.Announcement{
			Name:      o.mdnsName,
			Address:   o.address,
			Interface: o.mdnsInterface,
			TLS:       o.cert.Enabled(),
			Version:   version.Version,
		})
		if err != nil {
			log.Printf("sem anúncio mDNS: %v", err)
		} else {
			defer stopMDNS()
			log.Printf("anunciado na rede local como %s.local", o.mdnsName)
		}
	}
	return api.ServePanel(ctx, l, o.address, o.ssh, o.cert, *guard)
}

// finishUpdate settles an update that was just installed. A start that failed before the
// panel served is undone here, after the panel lock and the database were released: the
// database comes back only if its schema changed, the previous binary returns, and the
// process restarts into it. A clean stop before confirmation only gives the attempt back.
func finishUpdate(ctx context.Context, guard *update.Guard, err error) error {
	if guard.Confirmed() {
		return err
	}
	if err == nil || errors.Is(err, api.ErrRestart) {
		guard.Interrupted()
		return err
	}
	if rollbackErr := guard.Rollback(ctx, err); rollbackErr != nil {
		return errors.Join(err, fmt.Errorf("não foi possível desfazer a atualização: %w", rollbackErr))
	}
	log.Printf("a versão nova não iniciou (%v); versão anterior restaurada", err)
	return api.ErrRestart
}

// errUsage requests full help: missing or unknown command.
var errUsage = errors.New("uso")

func execute(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	if args[0] == "--demo" || args[0] == "-demo" {
		args = append([]string{"painel"}, args...)
	}
	root := os.Getenv("LAB_RAIZ")
	if root == "" {
		root = "."
	}
	switch args[0] {
	case "painel":
		fs := flag.NewFlagSet("painel", flag.ContinueOnError)
		dir := fs.String("raiz", root, "diretório do laboratório")
		address := fs.String("endereco", "", "endereço do painel (padrão: :8090; demo: 127.0.0.1:8090)")
		demo := fs.Bool("demo", false, "demonstração local com dados descartáveis e testes simulados")
		mdnsName := fs.String("mdns", "lab-carga", "nome anunciado por mDNS na rede local (\"\" desliga o anúncio)")
		mdnsInterface := fs.String("mdns-interface", "", "anuncia o painel só nesta interface (padrão: as físicas da LAN)")
		certFile := fs.String("tls-cert", "", "certificado TLS em PEM; com -tls-key, o painel fala HTTPS")
		keyFile := fs.String("tls-key", "", "chave TLS em PEM")
		ssh := fs.String("ssh", "", "endereço do servidor SSH (vazio desliga)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New("argumentos inesperados para painel")
		}
		if *address == "" {
			*address = ":8090"
			if *demo {
				*address = "127.0.0.1:8090"
			}
		}
		if *demo && (*ssh != "" || *certFile != "" || *keyFile != "") {
			return errors.New("--demo não usa SSH nem TLS; abra a demonstração pelo endereço local")
		}
		cert := network.TLS{Certificate: *certFile, Key: *keyFile}
		if err := cert.Validate(); err != nil {
			return err
		}
		var guard *update.Guard
		err := servePanel(ctx, panelOptions{dir: *dir, address: *address, mdnsName: *mdnsName, mdnsInterface: *mdnsInterface, ssh: *ssh, cert: cert, demo: *demo}, &guard)
		return finishUpdate(ctx, guard, err)
	case "diagnostico":
		fs := flag.NewFlagSet("diagnostico", flag.ContinueOnError)
		dir := fs.String("raiz", root, "diretório do laboratório")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		l, err := lab.LoadLab(*dir)
		if err != nil {
			return err
		}
		defer l.DB.Close()
		rep := diagnostics.Run(ctx, l)
		diagnostics.Write(os.Stdout, rep)
		if !rep.OK {
			return errors.New("ambiente não está pronto para os testes")
		}
		return nil
	case "top":
		fs := flag.NewFlagSet("top", flag.ContinueOnError)
		address := fs.String("endereco", "", "endereço remoto do painel")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New("argumentos inesperados para top")
		}
		return top(ctx, root, *address)
	case "backup":
		fs := flag.NewFlagSet("backup", flag.ContinueOnError)
		name := fs.String("nome", "", "nome do backup")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New("argumentos inesperados para backup")
		}
		l, err := lab.LoadLab(root)
		if err != nil {
			return err
		}
		defer l.DB.Close()
		file, err := backup.CreateManual(ctx, l.DB.DB, l.Root, l.Config.Backup, *name)
		if err == nil {
			fmt.Println(file)
		}
		return err
	case "restaurar":
		if len(args) != 2 {
			return errors.New("uso: lab-carga restaurar <arquivo>")
		}
		return backup.Restore(ctx, root, args[1])
	case "importar":
		if len(args) != 2 {
			return errors.New("uso: lab-carga importar <arquivo.tar.gz>")
		}
		o, err := migration.Import(ctx, root, args[1])
		if err != nil {
			return err
		}
		fmt.Printf("importado de %s: %d usuário(s), %d projeto(s), %d teste(s)\nbanco anterior: %s\ndados anteriores: %s\n",
			o.Import.Manifest.Host, o.Import.Users, o.Import.Projects, o.Import.Runs, o.SafetyBackup, o.PreviousDir)
		return nil
	case "drenar":
		fs := flag.NewFlagSet("drenar", flag.ContinueOnError)
		timeout := fs.Duration("prazo", 3*time.Hour, "prazo para ficar ocioso")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 || *timeout <= 0 {
			return errors.New("prazo ou argumentos inválidos")
		}
		return drain(ctx, root, *timeout)
	case "usuario":
		return runUser(root, args[1:])
	case "versao":
		if len(args) != 1 {
			return errors.New("argumentos inesperados para versao")
		}
		fmt.Printf("versão: %s\ncommit: %s\ndata: %s\n", version.Version, version.Commit, version.Date)
		return nil
	default:
		return errUsage
	}
}

func serveDemo(ctx context.Context, address string) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil || (host != "localhost" && !net.ParseIP(host).IsLoopback()) {
		return errors.New("--demo aceita apenas endereço de loopback, como 127.0.0.1:8090")
	}
	root, err := os.MkdirTemp("", "lab-carga-demo-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	l, err := lab.LoadLab(root)
	if err != nil {
		return err
	}
	defer l.Close()
	l.Demo = true
	if err := api.SeedDemo(l); err != nil {
		return fmt.Errorf("preparar demonstração: %w", err)
	}
	log.Print("DEMONSTRAÇÃO: dados simulados e descartáveis; sem Docker, Git, GitHub, SSH ou anúncio na rede; LAB_RAIZ ignorada")
	return api.ServePanel(ctx, l, address, "", network.TLS{}, nil)
}

func drain(ctx context.Context, root string, timeout time.Duration) error {
	b, err := os.ReadFile(filepath.Join(root, "dados", "interno.json"))
	if err != nil {
		return err
	}
	var internal struct {
		Address string `json:"endereco"`
		Token   string `json:"token"`
	}
	if err := json.Unmarshal(b, &internal); err != nil {
		return err
	}
	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, internal.Address+"/api/interno/drenar", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+internal.Token)
	expired := make(chan struct{})
	timer := time.AfterFunc(timeout, func() { close(expired); cancel() })
	defer timer.Stop()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		select {
		case <-expired:
			return errors.New("prazo de drenagem esgotado")
		default:
			return err
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("drenagem recusada: %s", resp.Status)
	}
	scanner := bufio.NewScanner(resp.Body)
	idle := false
	for scanner.Scan() {
		line := scanner.Text()
		fmt.Println(line)
		if line == "ocioso" && !idle {
			idle = true
			timer.Stop()
		}
	}
	if idle && (ctx.Err() != nil || scanner.Err() == nil) {
		return nil
	}
	select {
	case <-expired:
		return errors.New("prazo de drenagem esgotado")
	default:
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return errors.New("conexão encerrada antes de ficar ocioso")
}
