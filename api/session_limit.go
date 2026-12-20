package api

// SessionLimiter ends expired transactions using the charger's session clock.
// The loadpoint calls it serially, including during pauses and on disconnect.
type SessionLimiter interface {
	// EnforceSessionLimit requests a stop and reports whether charging must
	// stay disabled, even if the transaction end is still unconfirmed.
	EnforceSessionLimit(status ChargeStatus) (bool, error)
}
