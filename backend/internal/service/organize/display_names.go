package organize

import (
	"context"
	"errors"
	"log"
	"time"

	csvmerchant "github.com/gregwym/offbook/backend/internal/merchant"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// nameCSV gives entries readable names in their own cache table. The model is
// asked only about entries imported from a file. It uses the same model target,
// client, batch size, daily budget and failure backoff as classification, but
// never blocks classification, import or the ledger. Missing answers fall back to the local short name on reads.
func (s *Service) nameCSV(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// Keep the cache materialized even while the model is off or out of
	// budget. The local short name is the same visible name search matches;
	// model answers fill it in later.
	if _, err := repository.EnsureCSVDisplayNames(ctx, s.db); err != nil {
		return err
	}
	target, err := s.target(ctx)
	if err != nil || target == nil || s.DailyCalls <= 0 {
		// Classification reports settings errors in its own path. Naming is
		// optional and simply waits until the model is available.
		return nil
	}
	hidden, groups, err := s.dueNames(ctx)
	if err != nil {
		return err
	}
	if len(groups) == 0 {
		return nil
	}
	copyTarget := *target
	client, err := s.factory(&copyTarget)
	if err != nil {
		log.Printf("[job] csv display names: client: %v", err)
		return nil
	}
	namer, ok := client.(categorization.Namer)
	if !ok {
		return nil
	}
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		usable := groups[:0:0]
		for _, g := range groups {
			if csvmerchant.CSVDisplayInput(g.Description) == "" {
				_ = repository.RetryCSVDisplayName(ctx, s.db, g.UserID, g.InputKey, s.now().Add(24*time.Hour))
				continue
			}
			usable = append(usable, g)
		}
		groups = usable
		for i := 0; i < len(groups); {
			n := 1
			for n < max(s.Batch, 1) && i+n < len(groups) && groups[i+n].UserID == groups[i].UserID {
				n++
			}
			if err := s.nameCSVBatch(ctx, namer, hidden, groups[i:i+n]); errors.Is(err, errHiddenChanged) {
				break
			} else if err != nil {
				if errors.Is(err, errStopped) {
					return nil
				}
				return err
			}
			i += n
		}
		hidden, groups, err = s.dueNames(ctx)
		if err != nil {
			return err
		}
		if len(groups) == 0 {
			return nil
		}
	}
}

// dueNames lists what waits for a name, and the accounts hidden at the time.
func (s *Service) dueNames(ctx context.Context) ([]int64, []repository.CSVDisplayGroup, error) {
	hidden, err := s.runs.HiddenAccounts(ctx)
	if err != nil {
		return nil, nil, err
	}
	groups, err := repository.DueCSVDisplayGroups(ctx, s.db, s.now(), max(s.Batch, 1)*4)
	return hidden, groups, err
}

// maxNamesInUse is how many earlier names one request carries.
const maxNamesInUse = 100

// nameCSVBatch asks one batch. A garbled reply keeps its readable answers and
// asks the unanswered rows once more on their own; so do omissions and names
// that no longer say who was paid.
// What still has no answer gets a retry time and stays local in the meantime.
func (s *Service) nameCSVBatch(ctx context.Context, namer categorization.Namer, hidden []int64, groups []repository.CSVDisplayGroup) error {
	inUse, err := repository.CSVNamesInUse(ctx, s.db, groups[0].UserID, maxNamesInUse)
	if err != nil {
		return err
	}
	remaining := groups
	for try := 1; len(remaining) > 0; try++ {
		candidates := make([]categorization.NameCandidate, len(remaining))
		for i, g := range remaining {
			candidates[i] = categorization.NameCandidate{
				Ref: i, Direction: g.Direction(), Description: csvmerchant.CSVDisplayInput(g.Description),
			}
		}
		var verdicts []categorization.NameVerdict
		err := s.retry(ctx, hidden, func() error {
			day := s.now().UTC().Truncate(24 * time.Hour)
			used, err := s.runs.AutoCallsSince(ctx, day)
			if err != nil {
				return err
			}
			if used >= s.DailyCalls || !s.now().UTC().Before(day.Add(24*time.Hour)) {
				return errStopped
			}
			if err := repository.RecordCSVDisplayCall(ctx, s.db, s.now().UTC()); err != nil {
				return err
			}
			verdicts, err = namer.NameCSV(ctx, candidates, inUse)
			return err
		})
		if err != nil && !errors.Is(err, service.AnalysisInvalid) {
			if errors.Is(err, errStopped) || errors.Is(err, errHiddenChanged) {
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			at := s.now().Add(retryAfter(failure(err)))
			for _, g := range remaining {
				if merr := repository.RetryCSVDisplayName(ctx, s.db, g.UserID, g.InputKey, at); merr != nil {
					return merr
				}
			}
			return err
		}
		answered := make([]bool, len(remaining))
		for _, v := range verdicts {
			if v.Ref < 0 || v.Ref >= len(remaining) || answered[v.Ref] {
				continue
			}
			name := csvmerchant.FixCapitals(categorization.NormalizeCSVDisplayName(v.Name))
			if name == "" || !csvmerchant.NamesCSVSubject(candidates[v.Ref].Description, name) {
				continue
			}
			answered[v.Ref] = true
			g := remaining[v.Ref]
			if err := repository.SaveCSVDisplayName(ctx, s.db, g.UserID, g.InputKey, name); err != nil {
				return err
			}
		}
		var rest []repository.CSVDisplayGroup
		for i, g := range remaining {
			if !answered[i] {
				rest = append(rest, g)
			}
		}
		if len(rest) == 0 {
			return nil
		}
		if try == 1 {
			remaining = rest
			continue
		}
		at := s.now().Add(retryAfter(string(service.AnalysisInvalid)))
		for _, g := range rest {
			if err := repository.RetryCSVDisplayName(ctx, s.db, g.UserID, g.InputKey, at); err != nil {
				return err
			}
		}
		return nil
	}
	return nil
}
