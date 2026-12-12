package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/aprendomx/smsgate/server/internal/core"
	"github.com/aprendomx/smsgate/server/internal/store"
	"github.com/aprendomx/smsgate/server/internal/webhook"
)

// table imprime filas separadas por tabuladores, alineadas.
func table(header string, rows [][]any) error {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, header)
	for _, r := range rows {
		s := make([]string, len(r))
		for i, v := range r {
			s[i] = fmt.Sprint(v)
		}
		_, _ = fmt.Fprintln(w, strings.Join(s, "\t"))
	}
	return w.Flush()
}

func local(t *core.Time) string {
	if t == nil {
		return "-"
	}
	return t.Std().Local().Format("2006-01-02 15:04:05")
}

func orDash[T any](v *T) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprint(*v)
}

func (a *app) migrate(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return errUsage
	}
	v, err := a.st.SchemaVersion(ctx) // Open ya aplicó las migraciones
	if err == nil {
		fmt.Printf("Base %s en la versión %d\n", a.cfg.DB, v)
	}
	return err
}

func (a *app) phoneAdd(ctx context.Context, args []string) error {
	fs := flags()
	number := fs.String("number", "", "")
	public := fs.String("url", a.cfg.PublicURL, "")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	if *public == "" {
		return core.Errorf("", "define SMSGATE_PUBLIC_URL o usa --url https://sms.example.com")
	}
	id, token, err := a.st.AddPhone(ctx, pos[0], *number)
	if err != nil {
		return err
	}
	q, err := qrcode.New("smsgate://pair?"+url.Values{"url": {*public}, "token": {token}}.Encode(), qrcode.Medium)
	if err != nil {
		return err
	}
	fmt.Printf("Teléfono %s\nURL:   %s\nToken: %s\n\n%s\nEscanéalo con la app. El token no se volverá a mostrar.\n",
		id, *public, token, q.ToSmallString(false))
	return nil
}

func (a *app) phoneList(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return errUsage
	}
	list, err := a.st.Phones(ctx, true)
	if err != nil {
		return err
	}
	var rows [][]any
	for _, p := range list {
		state := "offline"
		if p.RevokedAt != nil {
			state = "revocado"
		} else if p.Online {
			state = "online"
		}
		rows = append(rows, []any{p.ID, p.Name, orDash(p.Number), state, local(p.LastSeen), orDash(p.Battery), p.AppVersion})
	}
	return table("ID\tNOMBRE\tNÚMERO\tESTADO\tVISTO\tBATERÍA\tVERSIÓN", rows)
}

// byID ejecuta una acción sobre un id y confirma el resultado.
func byID(ctx context.Context, args []string, done string, fn func(context.Context, string) error) error {
	pos, err := parse(flags(), args, 1)
	if err != nil {
		return err
	}
	if err := fn(ctx, pos[0]); err != nil {
		return err
	}
	fmt.Println(done)
	return nil
}

func (a *app) phoneRevoke(ctx context.Context, args []string) error {
	return byID(ctx, args, "Teléfono revocado", a.st.RevokePhone)
}

func (a *app) keyAdd(ctx context.Context, args []string) error {
	fs := flags()
	perm := fs.String("perm", "", "")
	phones := fs.String("phones", "", "")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	id, key, err := a.st.AddAPIKey(ctx, pos[0], *perm, strings.Split(*phones, ",")...)
	if err != nil {
		return err
	}
	fmt.Printf("API key %s\n%s\nGuárdala: no se volverá a mostrar.\n", id, key)
	return nil
}

func (a *app) keyList(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return errUsage
	}
	list, err := a.st.APIKeys(ctx)
	if err != nil {
		return err
	}
	var rows [][]any
	for _, k := range list {
		phones := "todos"
		if len(k.Phones) > 0 {
			phones = strings.Join(k.Phones, ",")
		}
		rows = append(rows, []any{k.ID, k.Name, strings.Join(k.Perms, ","), phones, local(&k.CreatedAt), local(k.LastUsed), local(k.RevokedAt)})
	}
	return table("ID\tNOMBRE\tPERMISOS\tTELÉFONOS\tCREADA\tÚLTIMO USO\tREVOCADA", rows)
}

func (a *app) keyRevoke(ctx context.Context, args []string) error {
	return byID(ctx, args, "API key revocada", a.st.RevokeAPIKey)
}

func (a *app) hookAdd(ctx context.Context, args []string) error {
	fs := flags()
	events := fs.String("events", "", "")
	noContent := fs.Bool("no-content", false, "")
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	if err := webhook.CheckURL(ctx, pos[0], a.cfg.AllowPrivate); err != nil {
		return err
	}
	h, err := a.st.AddWebhook(ctx, pos[0], *events, *noContent)
	if err != nil {
		return err
	}
	fmt.Printf("Webhook %s\nSecreto: %s\n", h.ID, h.Secret)
	return nil
}

func (a *app) hookList(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return errUsage
	}
	list, err := a.st.Webhooks(ctx)
	if err != nil {
		return err
	}
	var rows [][]any
	for _, h := range list {
		rows = append(rows, []any{h.ID, h.URL, strings.Join(h.Events, ","), !h.NoContent})
	}
	return table("ID\tURL\tEVENTOS\tCON CONTENIDO", rows)
}

func (a *app) hookTest(ctx context.Context, args []string) error {
	pos, err := parse(flags(), args, 1)
	if err != nil {
		return err
	}
	h, err := a.st.Webhook(ctx, pos[0])
	if err != nil {
		return err
	}
	body, err := store.EventBody("webhook.test", core.FromTime(time.Now()), map[string]string{"webhook_id": h.ID})
	if err != nil {
		return err
	}
	r := webhook.NewSender(a.cfg.AllowPrivate).Send(ctx, h.URL, h.Secret, body, 0)
	if !r.OK {
		return core.Errorf("", "la entrega falló: %s", r.Err)
	}
	fmt.Printf("Entregado: HTTP %d\n", r.Code)
	return nil
}

func (a *app) hookRemove(ctx context.Context, args []string) error {
	return byID(ctx, args, "Webhook eliminado", a.st.RemoveWebhook)
}

func (a *app) optoutList(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return errUsage
	}
	list, err := a.st.OptOuts(ctx)
	if err != nil {
		return err
	}
	var rows [][]any
	for _, o := range list {
		rows = append(rows, []any{o.Number, local(&o.CreatedAt)})
	}
	return table("NÚMERO\tDESDE", rows)
}

func (a *app) optoutRemove(ctx context.Context, args []string) error {
	return byID(ctx, args, "Baja eliminada", a.st.RemoveOptOut)
}

func (a *app) send(ctx context.Context, args []string) error {
	fs := flags()
	phoneID := fs.String("phone", "", "")
	sim := fs.Int("sim", -1, "")
	wait := fs.Duration("wait", 0, "")
	pos, err := parse(fs, args, 2)
	if err != nil {
		return err
	}
	r := store.NewMessages{To: []string{pos[0]}, Content: pos[1], PhoneID: *phoneID}
	if *sim >= 0 {
		r.SIM = sim
	}
	acc, rej, err := a.st.CreateMessages(ctx, r)
	if err != nil {
		return err
	}
	if len(rej) > 0 {
		return core.Errorf("", "rechazado: %s", rej[0].Code)
	}
	fmt.Printf("%s  %s  %s\n", acc[0].ID, acc[0].To, acc[0].Status)
	last := acc[0].Status
	for end := time.Now().Add(*wait); time.Now().Before(end) && !last.Final(); {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(300 * time.Millisecond):
		}
		m, err := a.st.Message(ctx, acc[0].ID)
		if err != nil {
			return err
		}
		if m.Status != last {
			last = m.Status
			fmt.Println(last, strings.Trim(orDash(m.Error), "-"))
		}
	}
	return nil
}

func (a *app) inbox(ctx context.Context, args []string) error {
	fs := flags()
	from := fs.String("from", "", "")
	limit := fs.Int("limit", 20, "")
	if _, err := parse(fs, args, 0); err != nil {
		return err
	}
	if n, err := core.NormalizeNumber(*from); err == nil {
		*from = n
	}
	list, err := a.st.InboundList(ctx, *from, nil, store.Page{Limit: max(1, *limit)})
	if err != nil {
		return err
	}
	var rows [][]any
	for _, m := range list {
		rows = append(rows, []any{local(&m.ReceivedAt), m.From, fmt.Sprintf("%q", *m.Content)})
	}
	return table("RECIBIDO\tDE\tMENSAJE", rows)
}
