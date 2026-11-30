package ui

import (
	"log"
	"sync"

	"github.com/tmc/apple/dispatch"
	"github.com/tmc/apple/foundation"
	"github.com/tmc/apple/objc"
	"github.com/tmc/apple/objc/objcbridge"
	un "github.com/tmc/apple/usernotifications"
)

type notificationAlertStatus string

const (
	notificationAlertsUnknown       notificationAlertStatus = "Notification status unavailable"
	notificationAlertsAvailable     notificationAlertStatus = "Notification alerts enabled"
	notificationAlertsDenied        notificationAlertStatus = "Notification permission denied"
	notificationAlertsDisabled      notificationAlertStatus = "Notification alerts disabled"
	notificationAlertsNotDetermined notificationAlertStatus = "Notification permission not requested"
)

// The presenter is called on the AppKit thread. The notification delegate also
// reads the live IDs from the system's notification callback threads.
type notificationPresenter struct {
	center          un.UNUserNotificationCenter
	delegate        objc.ID      // Owned until close, since the center holds a weak reference.
	open            func(string) // Invoked by the default notification click.
	fallback        func(string) // Invoked when an alert cannot be delivered.
	status          func(notificationAlertStatus)
	closed          bool
	settingsRead    uint64
	settingsWaiters []func(notificationAlertStatus)

	live sync.Map // notification ID to struct{}
}

var notificationCompletion = objcbridge.NewBlockInvoker()

// purego shares block descriptors by Go function type.
type notificationScheduleError objc.ID

var notificationScheduleSignature sync.Once

// The generated delegate omits selectors that receive Objective-C blocks.
var notificationDelegateClass = objc.NewDelegateClass("UNUserNotificationCenterDelegate",
	objc.DelegateMethod{
		Selector: "userNotificationCenter:willPresentNotification:withCompletionHandler:",
		Fn: func(self objc.ID, _ objc.SEL, _ objc.ID, notificationID objc.ID, completion objc.ID) {
			p, _ := objc.DelegateConfig(self).(*notificationPresenter)
			options := un.UNNotificationPresentationOptionNone
			var id string
			if p != nil {
				notification := un.UNNotificationFromID(notificationID)
				id = notification.Request().Identifier()
				if p.isLive(id) {
					options = un.UNNotificationPresentationOptionBanner | un.UNNotificationPresentationOptionList
				}
			}
			if err := notificationCompletion.Uint(completion, uint(options)); err != nil {
				log.Print(err)
			}
			if options != un.UNNotificationPresentationOptionNone && !p.isLive(id) {
				p.removeNative([]string{id})
			}
		},
	},
	objc.DelegateMethod{
		Selector: "userNotificationCenter:didReceiveNotificationResponse:withCompletionHandler:",
		Fn: func(self objc.ID, _ objc.SEL, _ objc.ID, responseID objc.ID, completion objc.ID) {
			if p, ok := objc.DelegateConfig(self).(*notificationPresenter); ok {
				response := un.UNNotificationResponseFromID(responseID)
				p.dispatchResponse(response.ActionIdentifier(), response.Notification().Request().Identifier())
			}
			if err := notificationCompletion.Void(completion); err != nil {
				log.Print(err)
			}
		},
	},
)

func newNotificationPresenter(open func(string), status func(notificationAlertStatus)) *notificationPresenter {
	p := &notificationPresenter{open: open, fallback: open, status: status}
	if foundation.GetBundleClass().MainBundle().BundleIdentifier() == "" {
		return p // UserNotifications requires a bundled application identity.
	}
	delegate, err := notificationDelegateClass.New(p, []bool{true, true})
	if err != nil {
		log.Print(err)
		return p
	}
	p.delegate = delegate
	p.center = un.GetUNUserNotificationCenterClass().CurrentNotificationCenter()
	p.center.SetDelegate(un.UNUserNotificationCenterDelegateObjectFromID(delegate))
	return p
}

func (p *notificationPresenter) refreshSettings() {
	p.readSettings(nil)
}

func (p *notificationPresenter) readSettings(report func(notificationAlertStatus)) {
	if p.closed {
		return
	}
	if p.center.ID == 0 {
		p.status(notificationAlertsUnknown)
		if report != nil {
			report(notificationAlertsUnknown)
		}
		return
	}
	if report != nil {
		p.settingsWaiters = append(p.settingsWaiters, report)
	}
	p.settingsRead++
	read := p.settingsRead
	block := objc.NewBlock(func(_ objc.Block, settingsID objc.ID) {
		status := readNotificationAlertStatus(settingsID)
		dispatch.MainQueue().Async(func() {
			// A settings refresh can overtake a request's settings query.
			if p.closed || read != p.settingsRead {
				return
			}
			waiters := p.settingsWaiters
			p.settingsWaiters = nil
			p.status(status)
			for _, report := range waiters {
				report(status)
			}
		})
	})
	defer block.Release() // The native API copies the block for asynchronous use.
	objc.Send[struct{}](p.center.ID, objc.Sel("getNotificationSettingsWithCompletionHandler:"), objc.ID(block))
}

func readNotificationAlertStatus(settingsID objc.ID) notificationAlertStatus {
	if settingsID == 0 {
		return notificationAlertsUnknown
	}
	settings := un.UNNotificationSettingsFromID(settingsID)
	switch settings.AuthorizationStatus() {
	case un.UNAuthorizationStatusNotDetermined:
		return notificationAlertsNotDetermined
	case un.UNAuthorizationStatusDenied:
		return notificationAlertsDenied
	case un.UNAuthorizationStatusAuthorized:
		if settings.AlertSetting() == un.UNNotificationSettingEnabled && settings.AlertStyle() != un.UNAlertStyleNone {
			return notificationAlertsAvailable
		}
		return notificationAlertsDisabled
	case un.UNAuthorizationStatusProvisional:
		return notificationAlertsDisabled
	default:
		return notificationAlertsUnknown
	}
}

func (p *notificationPresenter) requestAuthorization(done func(notificationAlertStatus)) {
	if p.closed {
		return
	}
	if p.center.ID == 0 {
		p.readSettings(done)
		return
	}
	block := objc.NewBlock(func(_ objc.Block, _ bool, errID objc.ID) {
		if errID != 0 {
			log.Print("Notification authorization failed")
		}
		dispatch.MainQueue().Async(func() { p.readSettings(done) })
	})
	defer block.Release()
	objc.Send[struct{}](p.center.ID, objc.Sel("requestAuthorizationWithOptions:completionHandler:"),
		uintptr(un.UNAuthorizationOptionAlert), objc.ID(block))
}

func (p *notificationPresenter) deliver(id string) {
	if p.closed || id == "" {
		return
	}
	if _, exists := p.live.LoadOrStore(id, struct{}{}); exists {
		return
	}
	p.readSettings(func(status notificationAlertStatus) {
		if !p.isLive(id) {
			return
		}
		if status == notificationAlertsAvailable {
			p.add(id)
			return
		}
		p.fallback(id)
	})
}

func (p *notificationPresenter) add(id string) {
	objc.AutoreleasePool(func() {
		content := un.NewUNMutableNotificationContent()
		defer objc.Send[struct{}](content.ID, objc.Sel("release"))
		content.SetTitle("Approval requested")
		content.SetBody("A request is waiting for review.")
		request := un.NewUNNotificationRequestWithIdentifierContentTrigger(id, content, nil)
		block := objc.NewBlock(func(_ objc.Block, errID notificationScheduleError) {
			// An add can reach the notification service after the first removal.
			if !p.isLive(id) {
				p.removeNative([]string{id})
				return
			}
			if errID != 0 {
				log.Print("Could not deliver notification")
				dispatch.MainQueue().Async(func() {
					if p.isLive(id) {
						p.fallback(id)
					}
				})
			}
		})
		defer block.Release()
		notificationScheduleSignature.Do(func() { objc.SetNSErrorBlockSignature(block) })
		objc.Send[struct{}](p.center.ID, objc.Sel("addNotificationRequest:withCompletionHandler:"), request.ID, objc.ID(block))
	})
}

func (p *notificationPresenter) isLive(id string) bool {
	_, ok := p.live.Load(id)
	return ok
}

func (p *notificationPresenter) withdraw(id string) {
	if _, exists := p.live.LoadAndDelete(id); exists {
		p.removeNative([]string{id})
	}
}

func (p *notificationPresenter) removeNative(ids []string) {
	if len(ids) == 0 || p.center.ID == 0 {
		return
	}
	objc.AutoreleasePool(func() {
		p.center.RemovePendingNotificationRequestsWithIdentifiers(ids)
		p.center.RemoveDeliveredNotificationsWithIdentifiers(ids)
	})
}

func notificationDefaultActionIdentifier() string {
	return un.UNNotificationDefaultActionIdentifier
}

func (p *notificationPresenter) dispatchResponse(action, id string) {
	if action == "" || action != notificationDefaultActionIdentifier() {
		return
	}
	dispatch.MainQueue().Async(func() {
		if !p.closed && id != "" {
			p.open(id)
		}
	})
}

func (p *notificationPresenter) close() {
	if p.closed {
		return
	}
	p.closed = true
	p.settingsWaiters = nil
	var ids []string
	p.live.Range(func(key, _ any) bool {
		ids = append(ids, key.(string))
		return true
	})
	p.live.Clear()
	p.removeNative(ids)
	if p.delegate != 0 {
		p.center.SetDelegate(nil)
		objc.Send[struct{}](p.delegate, objc.Sel("release"))
		p.delegate = 0
	}
}
