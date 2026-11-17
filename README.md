# csm — claude-subscription-manager

Use várias assinaturas do Claude Code na mesma máquina. Cada conta fica logada
no seu próprio perfil; configurações (CLAUDE.md, rules, plugins, hooks, skills…)
e sessões são compartilhadas. Quando uma conta bate o limite, o `csm` fecha o
Claude e continua a mesma conversa sozinho em outra conta do rodízio.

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
csm run               # abre na conta do rodízio que vence antes; troca sozinho no limite
csm use conta2        # abre direto numa conta, com rodízio ou não
csm rodizio adm off   # tira a conta do rodízio (on devolve; sem valor mostra)
csm modo balancear    # padrão: espalha o uso pela urgência (rodizio volta ao antigo)
csm run --balancear   # só nesta execução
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

### Modo balancear

Em vez de usar uma conta até o limite, o `csm run` abre na conta com maior
urgência: quanto do limite semanal sobra por hora até o reset, vezes a folga
da janela de 5h. Uma conta que vence amanhã com 50% livre vai antes de uma que
vence em 6 dias; uma conta com a janela de 5h quase cheia cede a vez.

- `csm modo balancear` vira o padrão; `csm modo rodizio` volta ao rodízio.
- `csm run --balancear` / `--rodizio` vale só para aquela execução.
- `csm status` mostra o modo e a ordem em que as contas seriam abertas agora.
- O balanceamento escolhe a conta ao abrir e ao trocar no limite. Ele nunca
  troca uma conversa aberta só para balancear: o cache de prompt é por conta,
  e a conta nova teria de reler o contexto inteiro.

### Troca automática

Quando o Claude para por limite, o `csm` percebe na hora, fecha o Claude, reabre a
mesma conversa na próxima conta e envia `continue`. O Claude já tinha parado,
então nenhum trabalho é cortado. Isso vale para `csm run` e `csm use`.

- **Confiança da pasta:** ao trocar, a conta destino herda a confiança que você já
  deu à pasta atual, para o Claude não parar nesse diálogo.
- **Saindo de conta com rodízio desligado:** o `csm` não troca sozinho, porque o
  contexto dela iria para outra conta. Ele avisa, e ao dar `/exit` pergunta `[S/n]`.
- **Sem conta disponível:** o Claude fica aberto e uma notificação mostra qual
  conta volta primeiro. O `csm` espera até esse reset (mais 1 minuto), confere o
  uso com `/usage` e, se a conta tiver limite, troca sozinho e envia `continue`.
  Sem horário conhecido, tenta de novo a cada 30 minutos. Se a conta atual voltar
  antes e o Claude já tiver respondido de novo, o `csm` não mexe. Vale também
  quando quem bate o limite são agentes em background: o Claude fica parado no
  menu "What do you want to do?" e o `csm` troca de conta mesmo assim. Serve para
  deixar o Claude trabalhando sem ninguém olhando.
- **Conta que já bateu o limite nesta execução:** só volta depois de 10 minutos e
  se o refresh confirmar que há limite.

A detecção usa os hooks `StopFailure` e `Stop` do Claude Code, passados por
`--settings` só para a sessão aberta pelo `csm`, sem alterar seu `settings.json`.
O `Stop` cobre o caso em que o Claude não dá erro: ele avisa o modelo que o limite
chegou, o modelo encerra e aparece `Usage limit reached · continuing
automatically`. O `csm` confirma pelo transcript, olhando só os avisos que o
próprio Claude Code grava no turno. Se você passar
seu próprio `--settings`, a troca automática fica desligada e vale a pergunta ao
sair com a conta em 95%.

Comandos sem conversa rodam direto, sem troca: `-p`, `--help`, `--version` e
argumentos que começam sem traço, como `csm use conta2 mcp list`.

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
