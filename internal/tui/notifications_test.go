package tui

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ThanhThien334/MangaHub/internal/udpnotify"
	"github.com/gdamore/tcell/v2"
)

func TestNotificationsAlongsideLibraryAndAcrossSessions(t *testing.T) {
	notifier := &syncTestNotifier{}
	tcpAddr, _ := startSyncTestHub(t, notifier, "127.0.0.1:0")
	httpServer := httptest.NewServer(newSyncTestRouter(t, notifier))
	t.Cleanup(httpServer.Close)
	udp, err := udpnotify.Listen("127.0.0.1:0", syncTestSecret, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- udp.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	a, screen := loginNetworkTestTUI(t, httpServer.URL, tcpAddr, udp.Addr().String(), "alice")
	b, bScreen := loginNetworkTestTUI(t, httpServer.URL, tcpAddr, udp.Addr().String(), "alice")
	other, _ := loginNetworkTestTUI(t, httpServer.URL, tcpAddr, udp.Addr().String(), "bob")
	aliceAPI := syncTestAPI(t, httpServer.URL, "alice")
	entry, err := aliceAPI.AddToLibrary(ctx, "manga-001", "reading")
	if err != nil {
		t.Fatal(err)
	}
	expectLibrary(t, a, 0, 1, "reading")
	expectLibrary(t, b, 0, 1, "reading")
	openSyncTestLibrary(t, b, bScreen)
	postMangaKey(t, screen, tcell.KeyCtrlN, 0)
	assertUIEventually(t, a, func() bool {
		return a.current == "notifications" && strings.Contains(a.notifications.panel.GetText(true), "OFF")
	})
	postMangaKey(t, screen, tcell.KeyRune, 'n')
	assertUIEventually(t, a, func() bool { return a.notifications.state == udpnotify.Subscribed })
	postMangaKey(t, screen, tcell.KeyEscape, 0)
	assertUIEventually(t, a, func() bool { return a.current == "main" })
	alert := udpnotify.Alert{MangaID: "manga-001", Title: "Lanterns Beyond the Vale", Chapter: 43, ReleasedAt: time.Now().UTC()}
	udp.Publish(alert)
	udp.Publish(alert)
	if _, err := aliceAPI.UpdateProgress(ctx, entry.ReadingProgress, 12); err != nil {
		t.Fatal(err)
	}
	expectLibrary(t, a, 12, 2, "reading")
	expectLibrary(t, b, 12, 2, "reading")
	assertUIEventually(t, a, func() bool {
		return a.notifications.unread == 1 && len(a.notifications.history) == 1 &&
			a.main.Notifications.GetLabel() == "Notifications (1)" && strings.Contains(a.status.GetText(true), "New chapter 43")
	})
	if !runOnMangaUI(t, b, func() bool { return len(b.notifications.history) == 0 }) ||
		!runOnMangaUI(t, other, func() bool { return len(other.notifications.history) == 0 }) {
		t.Fatal("OFF session received alert")
	}
	runOnMangaUI(t, b, func() bool {
		b.openNotifications()
		b.setNotificationIntent(true, "manga-002")
		return true
	})
	assertUIEventually(t, b, func() bool { return b.notifications.state == udpnotify.Subscribed })
	alert.Chapter = 44
	udp.Publish(alert)
	alert.MangaID = "manga-002"
	udp.Publish(alert)
	assertUIEventually(t, b, func() bool {
		return len(b.notifications.history) == 1 && b.notifications.history[0].MangaID == "manga-002"
	})
	assertUIEventually(t, a, func() bool { return len(a.notifications.history) == 3 })
	postMangaKey(t, screen, tcell.KeyCtrlN, 0)
	assertUIEventually(t, a, func() bool {
		return a.current == "notifications" && a.notifications.unread == 0 && a.main.Notifications.GetLabel() == "Notifications"
	})
	var oldSeq uint64
	runOnMangaUI(t, a, func() bool {
		s := a.notifications
		oldSeq = s.intent.Seq
		for chapter := int32(100); chapter < 205; chapter++ {
			item := udpnotify.Alert{MangaID: "manga-001", Title: "Lanterns", Chapter: chapter, ReleasedAt: time.Now()}
			a.receiveNotification(s, udpnotify.Update{Seq: oldSeq, Alert: &item})
		}
		return true
	})
	assertUIEventually(t, a, func() bool {
		history := a.notifications.history
		return len(history) == notificationHistoryLimit && history[0].Chapter == 105 &&
			strings.Index(a.notifications.panel.GetText(true), "Chapter 204") < strings.Index(a.notifications.panel.GetText(true), "Chapter 105")
	})
	assertUIEventually(t, a, func() bool { return time.Since(a.notifications.lastToggle) >= 150*time.Millisecond })
	postMangaKey(t, screen, tcell.KeyRune, 'n')
	assertUIEventually(t, a, func() bool { return a.notifications.state == udpnotify.Off })
	if !runOnMangaUI(t, a, func() bool {
		alert.Chapter = 300
		a.receiveNotification(a.notifications, udpnotify.Update{Seq: oldSeq, Alert: &alert})
		return a.notifications.history[len(a.notifications.history)-1].Chapter == 204
	}) {
		t.Fatal("obsolete alert changed OFF history")
	}
	runOnMangaUI(t, a, func() bool { a.logout(); return true })
	signInSyncTestTUI(t, a, screen, "bob")
	assertUIEventually(t, a, func() bool {
		return a.notifications.state == udpnotify.Off && a.notifications.unread == 0 && len(a.notifications.history) == 0
	})
	expectLibrary(t, b, 12, 2, "reading")
}
