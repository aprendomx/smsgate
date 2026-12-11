package core

// Status es el estado de un mensaje saliente.
type Status string

// Estados posibles.
const (
	Queued     Status = "queued"
	Dispatched Status = "dispatched"
	Sent       Status = "sent"
	Delivered  Status = "delivered"
	Failed     Status = "failed"
	Expired    Status = "expired"
)

// Valid indica si s es un estado conocido.
func (s Status) Valid() bool {
	switch s {
	case Queued, Dispatched, Sent, Delivered, Failed, Expired:
		return true
	}
	return false
}

// Final indica si el estado ya no puede cambiar.
func (s Status) Final() bool { return s == Delivered || s == Failed || s == Expired }

// CanMove indica si se puede pasar de un estado a otro. Nunca se retrocede,
// pero sí se pueden saltar pasos, porque los eventos llegan desordenados.
func CanMove(from, to Status) bool {
	if from.Final() {
		return false
	}
	switch to {
	case Dispatched:
		return from == Queued
	case Sent:
		return from == Queued || from == Dispatched
	case Delivered, Failed:
		return true
	case Expired:
		return from == Queued || from == Dispatched
	}
	return false
}
