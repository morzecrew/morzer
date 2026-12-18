package tasksched

import "context"

var WithClock = withClock

// StateCount is how many tasks the state read finds in product's folder.
func StateCount(ctx context.Context, s *Supervisor, product string) (int, error) {
	all, err := s.states(ctx, product)
	return len(all), err
}
