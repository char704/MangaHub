package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ThanhThien334/MangaHub/internal/udpnotify"
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

const notificationHistoryLimit = 100

type notificationSession struct {
	cancel     context.CancelFunc
	intents    chan udpnotify.Intent
	intent     udpnotify.Intent
	state      udpnotify.State
	history    []udpnotify.Alert
	unread     int
	panel      *tview.TextView
	toast      string
	toastUntil time.Time
	lastToggle time.Time
}

func (a *App) startNotifications() {
	ctx, cancel := context.WithCancel(a.requestContext())
	session := &notificationSession{
		cancel: cancel, intents: make(chan udpnotify.Intent, 1), state: udpnotify.Off,
		panel: tview.NewTextView().SetScrollable(true).SetWordWrap(true),
	}
	session.panel.SetBorder(true).SetTitle(" Notifications ")
	a.notifications = session
	a.Register("notifications", tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(session.panel, 0, 1, true).AddItem(a.status, 1, 0, false))
	token := a.state.Token
	a.notificationWorkers.Add(1)
	go func() {
		defer a.notificationWorkers.Done()
		udpnotify.RunClient(ctx, a.udpAddr, token, session.intents, func(update udpnotify.Update) {
			a.Do(func() {
				if a.notifications == session && ctx.Err() == nil {
					a.receiveNotification(session, update)
				}
			})
		})
	}()
}

func (a *App) stopNotifications() {
	if a.notifications != nil {
		a.notifications.cancel()
		a.notifications = nil
		a.pages.RemovePage("notifications")
		a.renderNotificationStatus()
	}
}

func (a *App) openNotifications() {
	session := a.notifications
	session.unread = 0
	a.Navigate("notifications")
	a.ui.SetFocus(session.panel)
	a.renderNotifications()
}

func (a *App) notificationKey(event *tcell.EventKey) *tcell.EventKey {
	session := a.notifications
	switch {
	case event.Key() == tcell.KeyEscape:
		a.Navigate("main")
		a.ui.SetFocus(a.main.Form)
	case event.Key() == tcell.KeyRune && event.Rune() == 'n':
		if time.Since(session.lastToggle) >= 150*time.Millisecond {
			session.lastToggle = time.Now()
			a.setNotificationIntent(!session.intent.Enabled, "")
		}
	default:
		return event
	}
	return nil
}

func (a *App) setNotificationIntent(enabled bool, mangaID string) {
	s := a.notifications
	if enabled && s.intent.Enabled && s.intent.MangaID == mangaID {
		return
	}
	s.intent = udpnotify.Intent{Seq: s.intent.Seq + 1, Enabled: enabled, MangaID: mangaID}
	s.state = udpnotify.Off
	if enabled {
		s.state = udpnotify.Pending
	}
	// The socket only needs the latest intent. The UI is the sole producer.
	select {
	case <-s.intents:
	default:
	}
	s.intents <- s.intent
	a.renderNotifications()
}

func (a *App) receiveNotification(s *notificationSession, update udpnotify.Update) {
	if !s.intent.Enabled || update.Seq != s.intent.Seq {
		return
	}
	if update.Alert == nil {
		s.state = update.State
		a.renderNotifications()
		return
	}
	alert := *update.Alert
	for _, prev := range s.history {
		if prev.MangaID == alert.MangaID && prev.Chapter == alert.Chapter {
			return
		}
	}
	if len(s.history) == notificationHistoryLimit {
		copy(s.history, s.history[1:])
		s.history[len(s.history)-1] = alert
	} else {
		s.history = append(s.history, alert)
	}
	if a.current != "notifications" {
		s.unread = min(s.unread+1, notificationHistoryLimit)
	}
	s.toast = fmt.Sprintf("New chapter %d · %s", alert.Chapter, alert.Title)
	s.toastUntil = time.Now().Add(5 * time.Second)
	a.renderNotifications()
	a.renderNotificationStatus()
}

func (a *App) renderNotifications() {
	s := a.notifications
	label := "Notifications"
	if s.unread != 0 {
		label = fmt.Sprintf("Notifications (%d)", s.unread)
	}
	a.main.Notifications.SetLabel(label)
	if a.current != "notifications" {
		return
	}
	filter := s.intent.MangaID
	if filter == "" {
		filter = "All manga"
	}
	var text strings.Builder
	fmt.Fprintf(&text, "%s · %s\n[n] Toggle all-manga notifications   [Esc] Back\n[f] in Manga Details subscribes to that title.\n\n", s.state, filter)
	if len(s.history) == 0 {
		text.WriteString("No chapter alerts yet.")
	}
	for i := len(s.history) - 1; i >= 0; i-- {
		alert := s.history[i]
		fmt.Fprintf(&text, "%s · Chapter %d · %s\n", alert.Title, alert.Chapter, alert.ReleasedAt.Local().Format("2006-01-02 15:04:05 MST"))
	}
	s.panel.SetText(text.String()).ScrollToBeginning()
}

func (a *App) renderNotificationStatus() {
	text := a.healthText
	if s := a.notifications; s != nil && time.Now().Before(s.toastUntil) {
		text += "  |  " + s.toast
	}
	a.status.SetText(text)
}
