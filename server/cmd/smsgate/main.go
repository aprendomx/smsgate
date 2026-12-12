// Comando smsgate: servidor y administración del gateway de SMS.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/aprendomx/smsgate/server/internal/config"
	"github.com/aprendomx/smsgate/server/internal/core"
	"github.com/aprendomx/smsgate/server/internal/store"
)

const usage = `Uso:
  smsgate serve
  smsgate migrate
  smsgate phone add "nombre" [--number +52...] [--url https://...]
  smsgate phone list | revoke <id>
  smsgate apikey add "nombre" --perm send,read [--phones <id>,<id>]
  smsgate apikey list | revoke <id>
  smsgate webhook add https://... --events message.delivered,message.received [--no-content]
  smsgate webhook list | test <id> | remove <id>
  smsgate optout list | remove <número>
  smsgate send <número> "texto" [--phone <id>] [--sim <id>] [--wait 60s]
  smsgate inbox [--from <número>] [--limit 20]

La configuración se lee de variables SMSGATE_*; consulta docs/deploy.md.
`

var errUsage = errors.New("uso incorrecto")

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:])
	stop()
	var ce *core.Error
	switch {
	case err == nil:
	case errors.Is(err, errUsage), errors.Is(err, flag.ErrHelp):
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	case errors.As(err, &ce):
		fmt.Fprintln(os.Stderr, "Error:", ce.Msg)
		os.Exit(1)
	default:
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

type app struct {
	cfg config.Config
	st  *store.Store
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	group := args[0]
	commands := map[string]func(*app, context.Context, []string) error{
		"serve": (*app).serve, "migrate": (*app).migrate, "send": (*app).send, "inbox": (*app).inbox,
		"phone add": (*app).phoneAdd, "phone list": (*app).phoneList, "phone revoke": (*app).phoneRevoke,
		"apikey add": (*app).keyAdd, "apikey list": (*app).keyList, "apikey revoke": (*app).keyRevoke,
		"webhook add": (*app).hookAdd, "webhook list": (*app).hookList, "webhook test": (*app).hookTest, "webhook remove": (*app).hookRemove,
		"optout list": (*app).optoutList, "optout remove": (*app).optoutRemove,
	}
	cmd, rest := commands[group], args[1:]
	if cmd == nil && len(args) > 1 {
		cmd, rest = commands[group+" "+args[1]], args[2:]
	}
	if cmd == nil {
		return errUsage
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	st, err := store.Open(ctx, cfg.DB, store.Options{MessageTTL: cfg.MessageTTL, OptOutKeywords: cfg.OptOutKeywords})
	if err != nil {
		return err
	}
	return errors.Join(cmd(&app{cfg, st}, ctx, rest), st.Close())
}

// parse acepta opciones antes o después de los argumentos y exige exactamente n.
func parse(fs *flag.FlagSet, args []string, n int) ([]string, error) {
	fs.SetOutput(new(strings.Builder))
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, errUsage
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if len(pos) != n {
		return nil, errUsage
	}
	return pos, nil
}

func flags() *flag.FlagSet { return flag.NewFlagSet("smsgate", flag.ContinueOnError) }
