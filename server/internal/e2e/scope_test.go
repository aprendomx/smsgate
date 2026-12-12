package e2e

import (
	"testing"
	"time"

	"github.com/aprendomx/smsgate/server/internal/core"
	"github.com/aprendomx/smsgate/server/internal/proto"
)

// Una llave limitada a un teléfono solo envía por él y solo ve lo suyo.
func TestKeyScopedToPhone(t *testing.T) {
	w := start(t)
	ctx := t.Context()
	two, _, err := w.st.AddPhone(ctx, "dos", "")
	w.ok(err)
	_, scoped, err := w.st.AddAPIKey(ctx, "solo dos", "send,read", two)
	w.ok(err)
	full := w.key

	// La llave sin límite ve un mensaje del teléfono uno.
	other := w.call("POST", "/v1/messages", `{"to":"5512345678","content":"de uno","phone_id":"`+w.phoneID+`"}`, 202)
	otherID := other["messages"].([]any)[0].(map[string]any)["id"].(string)
	w.ok(w.st.AddInbound(ctx, w.phoneID, proto.Inbound{ID: "i1", From: "5512345678", Content: "a uno", At: core.FromTime(time.Now())}))

	w.key = scoped
	v := w.call("POST", "/v1/messages", `{"to":"5512345678","content":"de dos"}`, 202)
	mine := v["messages"].([]any)[0].(map[string]any)["id"].(string)
	if m := w.call("GET", "/v1/messages/"+mine, "", 200); m["phone_id"] != two {
		t.Fatalf("%v", m)
	}
	w.call("POST", "/v1/messages", `{"to":"5512345678","content":"x","phone_id":"`+w.phoneID+`"}`, 403)
	w.call("GET", "/v1/messages/"+otherID, "", 404)
	w.call("GET", "/jobs/"+otherID, "", 404)
	w.call("GET", "/v1/inbound/i1", "", 404)
	if l := w.call("GET", "/v1/messages", "", 200)["messages"].([]any); len(l) != 1 {
		t.Fatalf("%v", l)
	}
	if l := w.call("GET", "/v1/inbound", "", 200)["inbound"].([]any); len(l) != 0 {
		t.Fatalf("%v", l)
	}
	if l := w.call("GET", "/v1/conversations/5512345678", "", 200)["items"].([]any); len(l) != 1 {
		t.Fatalf("%v", l)
	}
	if l := w.call("GET", "/v1/phones", "", 200)["phones"].([]any); len(l) != 1 || l[0].(map[string]any)["id"] != two {
		t.Fatalf("%v", l)
	}
	jobs := w.call("POST", "/send", `{"to":"5512345678","message":"legado"}`, 202)["jobs"].([]any)
	if m := w.call("GET", "/v1/messages/"+jobs[0].(map[string]any)["id"].(string), "", 200); m["phone_id"] != two {
		t.Fatalf("%v", m)
	}

	w.key = full
	if l := w.call("GET", "/v1/messages", "", 200)["messages"].([]any); len(l) != 3 {
		t.Fatalf("la llave sin límite ve %d", len(l))
	}
}
