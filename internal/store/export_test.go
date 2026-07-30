package store

import "context"

// historyRows counts raw price_history rows for a spec key. Test-only: the
// dedup rule is about how many rows get written, which no production caller
// needs to know but the tests must assert on.
func (s *Store) historyRows(ctx context.Context, specKey string) (int, error) {
	var n int64
	err := s.db.WithContext(ctx).Model(&priceRow{}).Where("spec_key = ?", specKey).Count(&n).Error
	return int(n), err
}
