package main

import (
	"braacketreplacement/internal/savedrankings"
	"errors"
	"log"
	"time"
	_ "time/tzdata"
)

func nightlyParryTime(now time.Time) time.Time {
	return time.Date(now.Year(), now.Month(), now.Day(), 23, 55, 0, 0, now.Location())
}

func runNightlyParry(location *time.Location, leagues []*app) {
	next := nightlyParryTime(time.Now().In(location))
	log.Printf("Nightly Parry sync scheduled for 11:55 p.m. America/Denver")
	for {
		timer := time.NewTimer(time.Until(next))
		<-timer.C
		// Run main first so the amateur pass sees this evening's event pages.
		for _, a := range leagues {
			if err := a.syncParryNightly(next); err != nil {
				log.Printf("Nightly Parry sync (%s): %v", a.league(), err)
			}
		}
		// Compute the next wall-clock time after each run, including across DST.
		now := time.Now().In(location)
		today := nightlyParryTime(now)
		if today.After(next) && now.Before(today) {
			next = today
		} else {
			next = today.AddDate(0, 0, 1)
		}
	}
}

func (a *app) syncParryNightly(scheduled time.Time) error {
	a.syncLock().Lock()
	defer a.syncLock().Unlock()

	runner, err := a.newManagedSyncRunner()
	if err != nil {
		return err
	}
	defer runner.repo.Close()
	started, err := runner.repo.ParrySeriesStartedSince(scheduled)
	if err != nil || started {
		return err
	}
	imported, err := runner.service.SyncParrySeries()
	a.invalidateImportedRankings(imported)
	log.Printf("Nightly Parry sync (%s) imported %d event(s)", a.league(), imported)
	if err != nil {
		return err
	}
	return a.refreshPublishedLocked()
}

// Called under the import lock so all three rankings see the same event data.
func (a *app) refreshPublishedLocked() error {
	service, err := openSavedRankingService(a.dbPath, a.league())
	if err != nil {
		return err
	}
	defer service.Close()
	entry, err := service.GetDefault()
	if errors.Is(err, savedrankings.ErrNotFound) {
		return nil
	}
	if err != nil || !entry.AutoRefresh {
		return err
	}
	snapshot, err := a.computeSavedRankingSnapshotLocked(snapshotQuery(entry))
	if err != nil {
		return err
	}
	if len(entry.Snapshot.Doubles) > 0 && len(snapshot.Doubles) == 0 {
		return errors.New("doubles unavailable, keeping published snapshot")
	}
	_, err = service.UpdateAutoRefreshSnapshot(entry.ID, snapshot)
	return err
}

func (a *app) invalidateImportedRankings(imported int) {
	if imported > 0 {
		a.cache.mu.Lock()
		clear(a.cache.items)
		a.cache.mu.Unlock()
	}
}
