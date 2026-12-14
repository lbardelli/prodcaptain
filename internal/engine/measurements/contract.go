package measurements

type Value struct {
	Availability string   `json:"availability"`
	Value        *float64 `json:"value"`
	Reason       *string  `json:"reason"`
	Source       *string  `json:"source"`
	Origin       *string  `json:"origin"`
	Precision    *string  `json:"precision"`
	Derivation   *string  `json:"derivation"`
	IncludedIn   []string `json:"included_in"`
}
type StringEvidence struct {
	Availability string  `json:"availability"`
	Value        *string `json:"value"`
	Reason       *string `json:"reason"`
}
type Identity struct {
	Adapter    *string `json:"adapter"`
	Model      *string `json:"model"`
	Provider   *string `json:"provider"`
	Effort     *string `json:"effort"`
	Provenance string  `json:"provenance"`
}
type ObservedIdentity struct {
	ID         string         `json:"identity_id"`
	Model      string         `json:"model"`
	Provider   StringEvidence `json:"provider"`
	Effort     StringEvidence `json:"effort"`
	Provenance string         `json:"provenance"`
}
type Lifecycle struct {
	State     string  `json:"state"`
	StartedAt *string `json:"started_at"`
	EndedAt   *string `json:"ended_at"`
}
type Cost struct {
	ID           string         `json:"cost_evidence_id"`
	Amount       Value          `json:"amount"`
	Currency     StringEvidence `json:"currency"`
	Scope        string         `json:"scope"`
	AllocationID string         `json:"allocation_id,omitempty"`
	Coverage     string         `json:"coverage"`
	Overlap      string         `json:"overlap"`
	Source       string         `json:"source"`
}
type Context struct {
	Consumer  string `json:"consumer"`
	ContextID string `json:"context_id"`
}
type Record struct {
	Type     string `json:"record_type"`
	ID       string `json:"record_id"`
	Revision int64  `json:"revision"`
	Version  int    `json:"measurement_schema_version"`
	Producer struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"producer"`
	Context Context `json:"original_consumer_context"`
	Payload Payload `json:"payload"`
	Digest  struct {
		Algorithm        string `json:"algorithm"`
		Canonicalization string `json:"canonicalization"`
		Value            string `json:"value"`
	} `json:"digest"`
}

// Payload is a read view, not a serializer. The complete verified raw record is
// retained alongside attribution, including all allocations and provenance.
type Payload struct {
	Type         string             `json:"record_type"`
	AttemptID    string             `json:"attempt_id"`
	InvocationID string             `json:"invocation_id"`
	SessionID    string             `json:"session_id"`
	Revision     int64              `json:"revision"`
	Version      int                `json:"measurement_schema_version"`
	Lifecycle    Lifecycle          `json:"lifecycle"`
	Adapter      string             `json:"adapter"`
	Outcome      string             `json:"outcome"`
	AttemptIDs   []string           `json:"attempt_ids"`
	ZeroDispatch bool               `json:"zero_dispatch"`
	Requested    Identity           `json:"requested_identity"`
	Resolved     Identity           `json:"resolved_identity"`
	Observed     []ObservedIdentity `json:"observed_identities"`
	Tokens       map[string]Value   `json:"tokens"`
	Costs        []Cost             `json:"provider_reported_costs"`
	Completeness map[string]string  `json:"completeness"`
	Diagnostics  []string           `json:"diagnostics"`
	Context      *Context           `json:"consumer_context"`
}
