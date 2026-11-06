# csm — claude-subscription-manager

Use várias assinaturas do Claude Code na mesma máquina. Cada conta fica logada
no seu próprio perfil; configurações (CLAUDE.md, rules, plugins, hooks, skills…)
e sessões são compartilhadas. Quando uma conta chega no limite, o `csm` avisa e,
ao sair, continua a mesma conversa em outra conta do rodízio.

macOS e Linux.

## Instalar

```sh
curl -fsSL https://raw.githubusercontent.com/OWNER/claude-subscription-manager/main/install.sh | sh
```

## Uso

```sh
csm add conta2        # cria o perfil e abre o Claude para /login
csm add adm --sem-rodizio  # conta que só abre com csm use
csm status            # uso 5h / 7 dias de cada conta
csm status --refresh  # atualiza o uso antes de mostrar
csm refresh           # atualiza o uso de todas as contas (não gasta limite)
csm run               # abre na conta do rodízio que vence antes; troca ao acabar
csm use conta2        # abre direto numa conta, com rodízio ou não
csm rodizio adm off   # tira a conta do rodízio (on devolve; sem valor mostra)
csm remove conta2     # remove o perfil e o login dele
csm sync              # recria links e copia MCP servers do principal
csm doctor            # diagnóstico
```

Argumentos extras vão direto para o Claude: `csm run --continue --model opus`.
`--dsp` é atalho para `--dangerously-skip-permissions`: `csm run --dsp`.

### Rodízio

Toda conta entra no rodízio, a não ser que você desligue.

- **Rodízio ligado:** o `csm run` pode abrir a conta, e outra conta pode trocar
  para ela ao bater o limite.
- **Rodízio desligado:** a conta só abre com `csm use <nome>`. Serve, por exemplo,
  para uma conta da empresa que não pode ser usada em outros projetos.
- **Primeira conta:** a conta em que a execução começou continua disponível até
  o fim dela, mesmo com rodízio desligado. `csm use adm` pode trocar para as
  contas com rodízio e voltar para `adm` depois do reset, mas nunca vai para
  outra conta com rodízio desligado.

Para não perder tokens, o `csm` escolhe a conta cujo limite semanal reseta
primeiro, entre as que estão abaixo do limite. Em empate, vale a de menor uso.
Contas sem data de reset semanal ficam por último. A escolha acontece ao abrir e
ao trocar; uma conversa aberta não muda de conta sozinha.

Sem nenhuma conta disponível, o `csm` mostra qual volta primeiro e quando. Nesse
caso o `csm run` não abre o Claude; `csm use <nome>` abre mesmo assim.

`csm use` também oferece a troca ao bater o limite. A exceção são comandos sem
conversa, que rodam direto: `-p`, `--help`, `--version` e argumentos que começam
sem traço, como `csm use conta2 mcp list`.

### Vários terminais

Cada `csm run` segue a sua própria conversa pelo ID da sessão, então a troca de
conta retoma a conversa daquele terminal, mesmo com vários terminais na mesma
pasta:

- conversa nova → `csm` abre com `--session-id <id>` e retoma por esse id;
- `--continue` → fixa a conversa mais recente no momento em que abre;
- `--resume <id>` → segue esse id;
- `--resume` (lista) → se não der para saber qual foi escolhida, a nova conta
  abre a lista para você escolher.

## Como funciona

- Conta principal: seu `~/.claude` atual, nunca alterado.
- Outras contas: `~/.claude-profiles/<nome>`, aberto com `CLAUDE_CONFIG_DIR`.
- Compartilhado por link simbólico: CLAUDE.md, settings.json, rules, agents,
  commands, skills, plugins, hooks, statusline, projects (sessões), history,
  file-history, plans, tasks, todos. Pastas extras: `extraShared` em
  `~/.claude-profiles/csm.json`.
- Separado por conta: login, `.claude.json` (MCP servers copiados na criação),
  caches.
- Uso lido do cache interno do Claude Code (`cachedUsageUtilization`). Para
  manter atualizado, o `csm` abre o Claude num terminal virtual, roda `/usage`
  e sai (~15s, sem enviar mensagem ao modelo). O `csm run` faz isso sozinho
  para contas sem dados ou com dados de mais de 1h, e confere a conta de
  destino antes de oferecer a troca. Se a tela do Claude mudar, o refresh
  falha com aviso e o `csm` usa os dados antigos.

## Segurança

O `csm` nunca lê, mostra ou copia tokens. `remove` só apaga dentro de
`~/.claude-profiles`, desfaz links sem seguir o destino e recusa o perfil principal.

## Desenvolvimento

```sh
./scripts/go test ./...     # baixa o Go para .tools/ na primeira vez
./scripts/go build -o build/csm ./cmd/csm
```
