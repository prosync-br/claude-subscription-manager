package runner

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// nextAccount is the account launch closed Claude for. manual means the user
// asked for it (csm trocar), not the limit.
type nextAccount struct {
	name   string
	manual bool
}

// takeSwitch returns the profile a csm trocar asked for and clears the request.
func takeSwitch(path string) string {
	if path == "" {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	_ = os.Remove(path)
	return strings.TrimSpace(string(b))
}

// RequestSwitch asks the csm run that opened this Claude (its CSM_SWITCH file)
// to continue the conversation on name.
func RequestSwitch(path, name string) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(name), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// SwitchTarget checks the account a csm trocar from current asks for: name, or
// with no name the best other account by the current mode. same reports that
// name is the account already in use. Rotation off does not stop it: the
// user asked for that account.
func (r Runner) SwitchTarget(current, name string) (target string, same bool, err error) {
	now := r.Now()
	if name == "" {
		pool := r.pool(current)
		next, ok := r.pick(pool, current, now)
		if !ok {
			return "", false, errors.New(r.noAccountMsg(pool, now))
		}
		return next.Name, false, nil
	}
	if !r.Reg.Has(name) {
		return "", false, fmt.Errorf("perfil %q não existe (veja csm list)", name)
	}
	if name == current {
		return name, true, nil
	}
	if r.LoggedIn != nil && !r.LoggedIn(name) {
		return "", false, fmt.Errorf("%s não tem login: rode csm use %s e faça /login", name, name)
	}
	u := r.usageOf(name)
	if u.Inactive {
		return "", false, fmt.Errorf("%s está com a assinatura inativa (sem plano pago)", name)
	}
	if u.Effective(now) >= 100 {
		w := u.SevenDay
		if u.FiveHour.At(now) >= 100 {
			w = u.FiveHour
		}
		if w.ResetsAt.IsZero() {
			return "", false, fmt.Errorf("%s está no limite", name)
		}
		return "", false, fmt.Errorf("%s está no limite até %s", name, w.ResetsAt.Local().Format("02/01 15:04"))
	}
	return name, false, nil
}
