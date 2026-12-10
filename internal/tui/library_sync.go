package tui

import (
	"context"
	"errors"
	"net/http"

	"github.com/ThanhThien334/MangaHub/internal/client"
	"github.com/ThanhThien334/MangaHub/internal/tcpsync"
)

const snapshotBufferLimit = 64

type librarySession struct {
	ctx           context.Context
	cancel        context.CancelFunc
	token         string
	status        string
	items         []client.LibraryItem
	loaded        bool
	snapshot      context.CancelFunc
	buffer        []tcpsync.Message
	refreshAgain  bool
	snapshotError string
	view          *libraryView
	busy          bool
	retry         func()
	message       string
}

func (a *App) startLibrarySession() {
	a.stopLibrarySession()
	ctx, cancel := context.WithCancel(a.requestContext())
	s := &librarySession{ctx: ctx, cancel: cancel, token: a.state.Token, status: tcpsync.Offline}
	a.personal = s
	if a.tcpAddr == "" {
		return
	}
	s.status = tcpsync.Connecting
	a.libraryWorkers.Go(func() {
		tcpsync.RunClient(ctx, a.tcpAddr, s.token, func(update tcpsync.ClientUpdate) {
			a.Do(func() {
				if a.personal == s && ctx.Err() == nil {
					a.acceptSyncUpdate(s, update)
				}
			})
		})
	})
}

func (a *App) stopLibrarySession() {
	if s := a.personal; s != nil {
		s.cancel()
		a.api.SetSyncSession(s.token, "")
		a.pages.RemovePage("library-dialog")
		a.pages.RemovePage("library")
		a.personal = nil
	}
}

func (a *App) acceptSyncUpdate(s *librarySession, update tcpsync.ClientUpdate) {
	if update.Status != "" {
		s.status = update.Status
		a.api.SetSyncSession(s.token, update.SessionID)
		if update.Status == tcpsync.Connected {
			cancelRequest(&s.snapshot)
			a.refreshLibrary(s)
		}
		a.renderLibrary()
		return
	}
	if s.snapshot != nil {
		if len(s.buffer) == snapshotBufferLimit {
			s.refreshAgain = true
		} else {
			s.buffer = append(s.buffer, update.Message)
		}
		return
	}
	if !applyLibraryEvent(s.items, update.Message) {
		a.refreshLibrary(s)
	}
	a.renderLibrary()
}

func (a *App) refreshLibrary(s *librarySession) {
	if s.snapshot != nil {
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.snapshot = cancel
	s.snapshotError = ""
	s.buffer = s.buffer[:0]
	s.refreshAgain = false
	a.renderLibrary()
	runLibrary(a, s, ctx, a.api.ListLibrary, func(items []client.LibraryItem, err error) {
		cancelRequest(&s.snapshot)
		if err != nil {
			s.snapshotError = err.Error() + " Press r to refresh."
			a.renderLibrary()
			return
		}
		for _, event := range s.buffer {
			if !applyLibraryEvent(items, event) {
				s.refreshAgain = true
			}
		}
		if s.refreshAgain {
			a.refreshLibrary(s)
			return
		}
		// A local progress acknowledgement may be newer than the in-flight snapshot.
		for _, previous := range s.items {
			mergeProgress(items, previous.ReadingProgress)
		}
		s.items = items
		s.loaded = true
		s.buffer = s.buffer[:0]
		a.renderLibrary()
	})
}

func applyLibraryEvent(items []client.LibraryItem, event tcpsync.Message) bool {
	if event.Type != "progress_updated" || event.Payload == nil {
		return false
	}
	p := event.Payload
	return mergeProgress(items, client.ReadingProgress{MangaID: p.MangaID, EntryID: p.EntryID, Chapter: p.Chapter, Version: p.Version})
}

// A false result requires an authoritative snapshot for an unknown or replaced entry.
func mergeProgress(items []client.LibraryItem, progress client.ReadingProgress) bool {
	for i := range items {
		item := &items[i]
		if item.MangaID != progress.MangaID {
			continue
		}
		if item.EntryID != progress.EntryID || progress.EntryID == "" {
			return false
		}
		if progress.Version > item.Version {
			item.Chapter, item.Version = progress.Chapter, progress.Version
			if progress.UpdatedAt != "" {
				item.UpdatedAt = progress.UpdatedAt
			}
		} else if progress.Version == item.Version && item.UpdatedAt == "" {
			item.UpdatedAt = progress.UpdatedAt
		}
		return true
	}
	return false
}

func runLibrary[T any](a *App, s *librarySession, ctx context.Context, fetch func(context.Context) (T, error), show func(T, error)) {
	a.libraryWorkers.Go(func() {
		result, err := fetch(ctx)
		if ctx.Err() != nil {
			return
		}
		a.Do(func() {
			if a.personal != s || ctx.Err() != nil {
				return
			}
			var apiErr *client.APIError
			if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusUnauthorized {
				a.logout()
				a.login.SetMessage("Your session expired. Please log in again.", true)
				return
			}
			show(result, err)
		})
	})
}
