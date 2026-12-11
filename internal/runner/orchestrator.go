package runner

import (
	"fmt"
	"slices"
	"strings"

	"claude-subscription-manager/internal/runs"
)

// orchestratorPrompt tells the session csm drives how to hand work to other
// accounts. Short on purpose: it rides on every request (cached).
const orchestratorPrompt = `csm: há outras contas Claude disponíveis. Para tarefas autocontidas, rode "csm delegar" via Bash: um executor noutra conta faz a tarefa nesta pasta e outra conta valida; você recebe um relatório curto.
- Brief: o que fazer, arquivo:linha exatos, critério de pronto e o teste a rodar. Nunca "leia tudo para entender".
- Use --pastas a/,b/ com as pastas que a tarefa pode mexer; tarefas com pastas diferentes rodam em paralelo.
- O executor roda código pelo ctx_execute; no Bash, executor e validador só rodam comandos liberados (leitura e git de leitura já vêm). Para testes/build, passe --permitir "Bash(go test *)" (repita para cada comando).
- O que cabe em ~10 chamadas de ferramenta, faça você mesmo: delegar tem custo fixo.
- Divida por fatia vertical (módulo inteiro), não por camada.
- Se for demorar, rode em background (run_in_background). Leia o relatório; não refaça o trabalho.
- Ao retomar, se o csm disser que há delegações pendentes, busque os relatórios antes de continuar.
- Nunca use --sem-context-mode nem --dsp, a não ser que o usuário peça.
- O csm não commita: commitar é com você ou com o usuário.`

// hasSystemPrompt reports a user system prompt flag, which csm leaves alone.
func hasSystemPrompt(args []string) bool {
	flags := []string{"--system-prompt", "--system-prompt-file", "--append-system-prompt", "--append-system-prompt-file"}
	return slices.ContainsFunc(args, func(a string) bool {
		return slices.ContainsFunc(flags, func(f string) bool { return a == f || strings.HasPrefix(a, f+"=") })
	})
}

// offersDelegation: csm drives the session, the account rotates (its context
// may go to others) and there is another account to delegate to.
func (r Runner) offersDelegation(name string, args []string) bool {
	return !hasSystemPrompt(args) && r.Reg.Rotates(name) && len(r.pool(name)) >= 2
}

func (r Runner) runs() runs.Store { return runs.Store{Dir: r.P.RunsDir()} }

// resumePrompt is what the next account gets after a limit: "continue", plus
// the session's delegations not yet delivered (the last 3), so the
// orchestrator picks up their reports.
func (r Runner) resumePrompt(id string) string {
	st := r.runs()
	pend := st.Pending(id)
	if len(pend) == 0 {
		return limitPrompt
	}
	if len(pend) > 3 {
		pend = pend[len(pend)-3:]
	}
	var parts []string
	for _, m := range pend {
		if st.Ready(m) {
			parts = append(parts, m.ID+" pronta → csm delegar --relatorio "+m.ID)
		} else {
			parts = append(parts, m.ID+" rodando → csm delegar --aguardar "+m.ID+" (em background)")
		}
	}
	return limitPrompt + ". Delegações desta sessão: " + strings.Join(parts, "; ") + "."
}

// warnRunning tells, on the way out, about delegations still working here.
func (r Runner) warnRunning() {
	cwd, err := r.cwd()
	if err != nil {
		return
	}
	if n := len(r.runs().Running(cwd)); n > 0 {
		fmt.Fprintf(r.Out, "csm: %d delegação(ões) ainda rodando (csm delegar --lista).\n", n)
	}
}
