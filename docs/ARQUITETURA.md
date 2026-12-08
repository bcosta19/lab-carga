# Arquitetura

- `cmd/lab-carga`: entrada de linha de comando e sinais de encerramento.
- Pacote raiz: arquivos do painel e runtime embutidos no executável.
- `internal/api`: rotas HTTP, painel, entrega do relatório e eventos SSE.
- `internal/lab`: modelos, serviço, fila, execução, detecção e relatórios.
- `internal/version`: metadados definidos na compilação.
- `internal/network`: anúncio mDNS do painel e configuração de TLS.
- `internal/diagnostics`: checagens do ambiente usadas por `lab-carga diagnostico` e `GET /api/diagnostico`.
- `internal/database`: persistência SQLite e migrações (golang-migrate, arquivos `.up.sql` embutidos).
- `internal/feedback`: relatos do painel e envio como issues no GitHub (labels, prints na branch `anexos-relatos`); também fornece o cliente do GitHub às releases.
- `internal/update`: atualização pelo painel a partir das releases do GitHub (download verificado, troca atômica do binário, confirmação na partida e volta automática).
- `internal/system`: monitoramento de CPU, memória, disco, rede e containers.
- `internal/backup`: rotina e retenção de backups do banco SQLite.
- `internal/auth`: autenticação de usuários, sessões e chaves SSH.
- `internal/sshserver`: servidor SSH com visualizador top TUI embutido.
- `internal/tui`: visualizador de terminal interativo (Bubble Tea).

```mermaid
graph TD
    CLI[cmd/lab-carga] --> API[internal/api]
    CLI --> TUI[internal/tui]
    CLI --> Diagnostics[internal/diagnostics]
    CLI --> Backup[internal/backup]
    CLI --> Database[internal/database]
    API --> Lab[internal/lab]
    CLI --> Network[internal/network]
    API --> Diagnostics
    API --> SSHServer[internal/sshserver]
    API --> Recursos[pacote raiz: embeds]
    Lab --> Database
    Lab --> Backup
    Lab --> Recursos
    Version[internal/version]
```

Handlers e apresentação HTTP entram na API; fila, persistência e execução ficam
no serviço. O relatório e os parâmetros ainda compartilham modelos com o executor.
Uma separação futura pode colocar modelos em uma dependência inferior e distribuir
as regras entre pacotes de peças, relatório e corrida, sem ciclos.
