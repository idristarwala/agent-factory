package model

import "encoding/json"

// triggerSpecJSON has the same fields as TriggerSpec without its JSON methods.
type triggerSpecJSON TriggerSpec

// MarshalJSON leaves the secret out and says only whether the domain set one.
// Stored records and API responses both go through here. The secret itself is
// kept in the trigger store.
func (t TriggerSpec) MarshalJSON() ([]byte, error) {
	t.HasSecret = t.HasSecret || t.Secret != ""
	return json.Marshal(triggerSpecJSON(t))
}

// UnmarshalJSON accepts a secret, so domain definitions can still declare one.
func (t *TriggerSpec) UnmarshalJSON(raw []byte) error {
	in := struct {
		*triggerSpecJSON
		Secret string `json:"secret"`
	}{triggerSpecJSON: (*triggerSpecJSON)(t)}
	if err := json.Unmarshal(raw, &in); err != nil {
		return err
	}
	t.Secret = in.Secret
	t.HasSecret = t.HasSecret || t.Secret != ""
	return nil
}
