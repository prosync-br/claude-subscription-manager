# csm — claude-subscription-manager

Use várias assinaturas do Claude Code na mesma máquina. Cada conta fica logada
no seu próprio perfil; configurações (CLAUDE.md, rules, plugins, hooks, skills…)
e sessões são compartilhadas. Quando uma conta chega no limite, o `csm` avisa e,
ao sair, continua a mesma conversa na conta com mais limite.

macOS e Linux.

## Instalar

```sh
curl -fsSL https://raw.githubusercontent.com/OWNER/claude-subscription-manager/main/install.sh | sh
```

## Uso

```sh
csm add conta2        # cria o perfil e abre o Claude para /login
csm status            # uso 5h / 7 dias de cada conta
csm run               # abre na conta com mais limite; troca ao acabar
csm use conta2        # abre direto numa conta
csm remove conta2     # remove o perfil e o login dele
csm sync              # recria links e copia MCP servers do principal
csm doctor            # diagnóstico
```

Argumentos para o Claude vão depois de `--`: `csm run -- --model opus`.

## Como funciona

- Conta principal: seu `~/.claude` atual, nunca alterado.
- Outras contas: `~/.claude-profiles/<nome>`, aberto com `CLAUDE_CONFIG_DIR`.
- Compartilhado por link simbólico: CLAUDE.md, settings.json, rules, agents,
  commands, skills, plugins, hooks, statusline, projects (sessões), history,
  file-history, plans, tasks, todos. Pastas extras: `extraShared` em
  `~/.claude-profiles/csm.json`.
- Separado por conta: login, `.claude.json` (MCP servers copiados na criação),
  caches.
- Uso lido do cache interno do Claude Code (`cachedUsageUtilization`). Se o
  formato mudar, o `csm` avisa e continua funcionando no modo manual.

## Segurança

O `csm` nunca lê, mostra ou copia tokens. `remove` só apaga dentro de
`~/.claude-profiles`, desfaz links sem seguir o destino e recusa o perfil principal.

## Desenvolvimento

```sh
./scripts/go test ./...     # baixa o Go para .tools/ na primeira vez
./scripts/go build -o build/csm ./cmd/csm
```
