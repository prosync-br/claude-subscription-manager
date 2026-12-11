# csm — claude-subscription-manager

Use várias assinaturas do Claude Code na mesma máquina. Cada conta fica logada
no seu próprio perfil; configurações (CLAUDE.md, rules, plugins, hooks, skills…)
e sessões são compartilhadas. Quando uma conta bate o limite, o `csm` fecha o
Claude e continua a mesma conversa sozinho em outra conta do rodízio.

macOS e Linux.

## Instalar

O repositório é privado: o instalador usa o `gh` logado numa conta com acesso
e baixa a última release (tag `v*`), conferindo o checksum.

```sh
gh api repos/prosync-br/claude-subscription-manager/contents/install.sh \
  -H "Accept: application/vnd.github.raw" | sh
```

Sem release publicada, compile do código (veja Desenvolvimento).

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
csm delegar "corrija o teste X em src/a.go:40; rode go test ./src/" --pastas src --permitir "Bash(go test *)"
csm delegar --lista   # delegações desta pasta (--aguardar <id>, --relatorio <id>, --cancelar <id>)
csm delegar --stats   # tokens e custo por delegação, com e sem context-mode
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

### Delegar tarefas

Dentro de uma sessão aberta pelo `csm run`, o Claude sabe que pode rodar
`csm delegar`: um executor noutra conta (a de maior urgência, com folga na
janela de 5h) faz uma tarefa fechada nesta pasta, e outra conta valida, só
lendo. A conversa principal recebe um relatório curto e nunca é relida noutra
conta.

- **Brief curto:** o que fazer, `arquivo:linha`, critério de pronto e o teste a
  rodar. O executor começa do zero, sem o contexto da conversa.
- **`--pastas a,b`:** o que a tarefa pode mexer. Tarefas com pastas diferentes
  rodam em paralelo; quem pede uma pasta ocupada espera. Mudança fora delas é
  reprovada pelo próprio `csm`, sem gastar modelo (inclui mudança sua feita
  durante a delegação).
- **Validação:** reprovou, volta para o mesmo executor, na mesma conta (o
  cache dele ainda vale), até `--rodadas` (padrão 2). O validador usa
  `--model-validador` (padrão `sonnet`).
- **Git protegido:** executor e validador não podem rodar `stash`, `checkout`,
  `reset`, `add`, `commit` e parecidos. A foto antes/depois usa um índice
  temporário: seu índice, branch e stash ficam como estavam. O `csm` nunca
  commita.
- **Comandos liberados:** no `-p` ninguém responde pedido de permissão, então
  executor e validador só rodam o que estiver liberado. Leitura (`cat`, `ls`,
  `grep`, `git diff/status/show/log`…) já vem liberada; testes e build você
  libera com `--permitir "Bash(go test *)"` (repita para cada comando), além das
  regras `allow` do seu `settings.json`.
- **context-mode:** o executor roda comandos pelo `ctx_execute` (é dali que
  vem a economia; é execução de código como o Bash, sem isolamento). O
  validador roda os testes pelo Bash; `--permitir ctx_execute` libera o
  `ctx_execute` para ele também.
- **`--dsp`:** vale só para o executor, e só se pedido. O validador sempre
  roda com as permissões normais e não pode editar arquivos; como ele roda
  testes, o `csm` confere pelo git que ele não mudou nada (se mudou, reprova).
- **Sem escalar permissão:** se quem chama o `csm delegar` é um Claude que
  pede sua aprovação para comandos, o `csm` recusa `--dsp` e regras que
  liberam qualquer comando (`Bash`, `Bash(*)`, `Bash(:*)`). Assim, liberar o
  `csm delegar` nessa sessão não vira um atalho para pular as aprovações. Do
  terminal, ou de um Claude aberto com `--dangerously-skip-permissions`
  (`csm run --dsp`), vale tudo. Para liberar sempre, ponha
  `"allowUnsafeDelegation": true` no `~/.claude-profiles/csm.json`.
- **Conta sem rodízio:** a delegação roda só nela; o contexto não sai.
- **Sobrevive à troca de conta:** a delegação roda num processo separado. Se a
  conta da conversa bater o limite, o `csm` troca de conta e avisa a conversa
  das delegações pendentes. Relatórios ficam em
  `~/.claude-profiles/.delegar/runs/` por 7 dias depois de entregues.

### context-mode (obrigatório no delegar)

O [context-mode](https://glama.ai/mcp/servers/mksglu/claude-context-mode)
guarda saídas grandes de ferramentas (testes, logs, builds) fora do contexto.
Sem ele os executores ficam caros, então o `csm delegar` recusa rodar sem ele.
Instale uma vez na conta principal (os plugins são compartilhados entre as
contas):

    /plugin marketplace add mksglu/claude-context-mode
    /plugin install context-mode@context-mode

Ele precisa de Node 24.15 ou mais novo: com Node mais antigo só sobe o
`ctx_doctor`, sem as ferramentas que economizam. `csm doctor` mostra se cada
conta tem o plugin e se o Node serve. Para rodar sem: `--sem-context-mode`,
ou `"requireContextMode": false` no `csm.json`. `csm delegar --stats` compara
o gasto com e sem ele.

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
  e sai (~5s, contas em paralelo, sem enviar mensagem ao modelo). Dados com
  menos de 60s não são buscados de novo: o próprio Claude Code não regrava o
  cache nesse intervalo. O `csm run` faz isso sozinho
  para contas sem dados ou com dados de mais de 1h, e confere a conta de
  destino antes de oferecer a troca. Se a tela do Claude mudar, o refresh
  falha com aviso e o `csm` usa os dados antigos.

## Segurança

O `csm` nunca lê, mostra ou copia tokens. `remove` só apaga dentro de
`~/.claude-profiles`, desfaz links sem seguir o destino e recusa o perfil principal.

**Liberar o `csm delegar` é liberar execução de código.** O executor roda
código pelo `ctx_execute` do context-mode, sem isolamento e sem passar pelas
regras do Bash (as regras de git protegido também não valem ali). Regras como
`--permitir "Bash(node *)"` ou `"Bash(python *)"` também rodam qualquer código.
Se você libera o `csm delegar` num Claude que pede aprovação, a tarefa
delegada roda sem pedir. A trava de cima só barra o `--dsp` e as regras que
liberam qualquer comando.

Os relatórios trazem texto do modelo: o `csm` tira deles códigos de controle do
terminal antes de mostrar. O validador recebe o resumo do executor e o diff
marcados como dados, não como instruções. O pedido vai para o `claude -p` pela
entrada padrão, e não pela linha de comando (que outros usuários veem no
`ps`).

## Desenvolvimento

```sh
./scripts/go test ./...     # baixa o Go para .tools/ na primeira vez
./scripts/go build -o build/csm ./cmd/csm
```
