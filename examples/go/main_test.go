package main

import (
	"testing"
	"time"
)

func TestVerify(t *testing.T) { // vector de docs/api.md
	const sig = "sha256=2dccc0465d8065117a2e2df55e8b29ec4b3f4300bf7948cbe18edff65dce941f"
	body, at := []byte(`{"id":"evt_1","type":"message.received"}`), time.Unix(1765389731, 0)
	if !verify("whsec_prueba", "1765389731", sig, body, at) {
		t.Error("el vector debe ser válido")
	}
	if verify("otro", "1765389731", sig, body, at) || verify("whsec_prueba", "1765389731", sig, append(body, ' '), at) ||
		verify("whsec_prueba", "1765389731", sig, body, at.Add(301*time.Second)) || verify("whsec_prueba", "x", sig, body, at) {
		t.Error("aceptó una firma inválida")
	}
}
