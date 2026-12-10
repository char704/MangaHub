package tui

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/ThanhThien334/MangaHub/internal/client"
	"github.com/ThanhThien334/MangaHub/internal/tui/screens"
)

type AppState struct {
	User  client.User
	Token string
}

type App struct {
	ui                  *tview.Application
	pages               *tview.Pages
	status              *tview.TextView
	api                 *client.APIClient
	state               AppState
	login               *screens.Login
	register            *screens.Register
	main                *screens.Main
	browser             *mangaBrowser
	details             *mangaDetails
	personal            *librarySession
	tcpAddr             string
	libraryWorkers      sync.WaitGroup
	udpAddr             string
	notifications       *notificationSession
	notificationWorkers sync.WaitGroup
	healthText          string
	current             string
	ctx                 context.Context
	cancel              context.CancelFunc
	screen              tcell.Screen
	ready               chan struct{}
	updates             sync.Map
}

func New(api *client.APIClient) *App {
	a := &App{
		ui:     tview.NewApplication(),
		pages:  tview.NewPages(),
		status: tview.NewTextView(),
		api:    api,
		ready:  make(chan struct{}),
	}
	a.login = screens.NewLogin(a.status, a.submitLogin, a.showRegister, a.quit)
	a.register = screens.NewRegister(a.submitRegister, a.showLogin, a.quit)
	a.pages.AddPage("login", a.login.View(a.status), true, false)
	a.pages.AddPage("register", a.register.View(a.status), true, false)
	a.Navigate("login")
	a.ui.SetRoot(a.pages, true)
	a.ui.SetFocus(a.login.Form)
	a.ui.SetInputCapture(a.onKey)
	a.ui.SetBeforeDrawFunc(func(screen tcell.Screen) bool {
		if a.screen == nil {
			a.screen = screen
			close(a.ready)
		}
		return false
	})
	a.ui.EnableMouse(true)
	return a
}

func NewWithTCP(api *client.APIClient, address string) *App {
	app := New(api)
	app.tcpAddr = address
	return app
}

func NewWithNetwork(api *client.APIClient, tcpAddr, udpAddr string) *App {
	app := NewWithTCP(api, tcpAddr)
	app.udpAddr = udpAddr
	return app
}

func (a *App) Register(name string, screen tview.Primitive) {
	a.pages.AddPage(name, screen, true, false)
}

func (a *App) Navigate(name string) {
	a.current = name
	a.pages.SwitchToPage(name)
}

func (a *App) Do(update func()) {
	ctx := a.requestContext()
	select {
	case <-a.ready:
	case <-ctx.Done():
		return
	}

	// Posting a key wakes tview without waiting for its event loop to finish the update.
	event := tcell.NewEventKey(tcell.KeyNUL, 0, tcell.ModNone)
	a.updates.Store(event, update)
	for ctx.Err() == nil {
		if err := a.screen.PostEvent(event); err == nil {
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Millisecond):
		}
	}
	a.updates.Delete(event)
}

func (a *App) onKey(event *tcell.EventKey) *tcell.EventKey {
	if update, ok := a.updates.LoadAndDelete(event); ok {
		update.(func())()
		return nil
	}
	if event.Key() == tcell.KeyCtrlC || event.Key() == tcell.KeyCtrlQ {
		a.quit()
		return nil
	}
	if a.current == "library" {
		return a.libraryKey(event)
	}
	if a.current == "notifications" {
		return a.notificationKey(event)
	}
	if a.current == "main" && a.notifications != nil && event.Key() == tcell.KeyCtrlN {
		a.openNotifications()
		return nil
	}
	if a.current == "main" && event.Key() == tcell.KeyCtrlL {
		a.openLibrary()
		return nil
	}
	return a.catalogKey(event)
}

func (a *App) Run() error {
	a.ctx, a.cancel = context.WithCancel(context.Background())
	defer func() {
		a.cancel()
		a.libraryWorkers.Wait()
		a.notificationWorkers.Wait()
		a.updates.Clear()
	}()
	go a.pollHealth(a.ctx)
	return a.ui.Run()
}

func (a *App) submitLogin(username, password string) {
	a.login.SetBusy(true)
	a.login.SetMessage("Signing in...", false)
	go func() {
		result, err := a.api.Login(a.requestContext(), username, password)
		a.Do(func() {
			a.login.SetBusy(false)
			if err != nil {
				a.login.SetMessage(err.Error(), true)
				return
			}
			a.state = AppState{User: result.User, Token: result.Token}
			a.openMain()
		})
	}()
}

func (a *App) submitRegister(username, email, password, confirm string) {
	if password != confirm {
		a.register.SetMessage("Passwords do not match.", true)
		return
	}
	if utf8.RuneCountInString(password) < 8 || len([]byte(password)) > 72 {
		a.register.SetMessage("Password must be at least 8 characters and at most 72 bytes.", true)
		return
	}
	a.register.SetBusy(true)
	a.register.SetMessage("Creating account...", false)
	go func() {
		user, err := a.api.Register(a.requestContext(), username, email, password)
		a.Do(func() {
			a.register.SetBusy(false)
			if err != nil {
				a.register.SetMessage(err.Error(), true)
				return
			}
			a.login.Username.SetText(user.Username)
			a.login.ClearPassword()
			a.login.SetMessage("Account created. Please log in.", false)
			a.Navigate("login")
			a.ui.SetFocus(a.login.Form)
		})
	}()
}

func (a *App) checkSession() {
	main := a.main
	if main == nil {
		return
	}
	a.main.SetBusy(true)
	a.main.SetMessage("Checking session...", false)
	go func() {
		user, err := a.api.Me(a.requestContext())
		a.Do(func() {
			if a.main != main {
				return
			}
			main.SetBusy(false)
			if err != nil {
				var apiErr *client.APIError
				if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusUnauthorized {
					a.logout()
					return
				}
				a.main.SetMessage(err.Error(), true)
				return
			}
			a.state.User = user
			a.main.SetMessage("Session is valid.", false)
		})
	}()
}

func (a *App) openMain() {
	a.api.SetToken(a.state.Token)
	a.startLibrarySession()
	a.main = screens.NewMain(a.state.User.Username, a.status, a.openBrowser, a.openLibrary, a.checkSession, a.logout, a.quit)
	if a.udpAddr != "" {
		a.startNotifications()
		a.main.AddNotifications(a.openNotifications)
	}
	a.pages.RemovePage("main")
	a.pages.AddPage("main", a.main.View(a.status), true, false)
	a.Navigate("main")
	a.ui.SetFocus(a.main.Form)
}

func (a *App) logout() {
	a.stopNotifications()
	a.stopLibrarySession()
	a.closeBrowser()
	a.pages.RemovePage("main")
	a.main = nil
	a.api.SetToken("")
	a.state = AppState{}
	a.login.ClearPassword()
	a.login.SetMessage("", false)
	a.register.ClearPasswords()
	a.register.SetMessage("", false)
	a.Navigate("login")
	a.ui.SetFocus(a.login.Form)
}

func (a *App) showLogin() {
	a.Navigate("login")
	a.ui.SetFocus(a.login.Form)
}

func (a *App) showRegister() {
	a.register.SetMessage("", false)
	a.Navigate("register")
	a.ui.SetFocus(a.register.Form)
}

func (a *App) quit() {
	if a.cancel != nil {
		a.cancel()
	}
	a.ui.Stop()
}

func (a *App) requestContext() context.Context {
	if a.ctx != nil {
		return a.ctx
	}
	return context.Background()
}

func (a *App) pollHealth(ctx context.Context) {
	check := func() {
		checkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := a.api.Health(checkCtx)
		cancel()

		if ctx.Err() != nil {
			return
		}
		a.Do(func() {
			if err != nil {
				a.healthText = "API: OFFLINE"
			} else {
				a.healthText = "API: OK"
			}
			a.renderNotificationStatus()
		})
	}

	check()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			check()
		}
	}
}
