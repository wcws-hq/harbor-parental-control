package server

import "context"

// sameString reports whether two optional strings are both unset or equal.
func sameString(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// syncAccounts records what a device reported about its accounts and applies
// the household rule. When the rule changed which child an account is mapped
// to, the revision is bumped and the device is told at once, so enforcement
// starts without waiting for a parent. It reports whether any account changed,
// so the caller can tell the phones.
func (s *Server) syncAccounts(ctx context.Context, deviceID string, seen []accountSeen) (bool, error) {
	res, err := s.store.SyncAccounts(ctx, deviceID, seen, ms(s.now()))
	if err != nil {
		return false, err
	}
	if res.Mapped {
		if err := s.policyChanged(ctx, policyScope{Devices: []string{deviceID}}); err != nil {
			return false, err
		}
	}
	return res.Changed, nil
}

// reconcileAccounts maps the standard accounts that no child is assigned to and
// that no parent has decided on to the default child. It runs when a child is
// added or the default changes, and pushes the new policy to the devices it
// changed.
func (s *Server) reconcileAccounts(ctx context.Context) error {
	devices, err := s.store.AssignUnassigned(ctx)
	if err != nil || len(devices) == 0 {
		return err
	}
	if err := s.policyChanged(ctx, policyScope{Devices: devices}); err != nil {
		return err
	}
	for _, id := range devices {
		s.publishDevice(ctx, id)
	}
	return nil
}
