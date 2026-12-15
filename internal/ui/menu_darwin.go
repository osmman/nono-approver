package ui

import (
	"github.com/tmc/apple/appkit"
	"github.com/tmc/apple/foundation"
	"github.com/tmc/apple/objc"
)

const useNotificationsKey = "UseReviewNotifications"

func menuAction(menu appkit.NSMenu, title, key string, action func()) appkit.NSMenuItem {
	item := appkit.NewMenuItemWithTitleActionKeyEquivalent(title, 0, key)
	item.SetActionHandler(action)
	menu.AddItem(item)
	item.Autorelease()
	return item
}

func (p *presenter) installMenu(extra func(appkit.NSMenu)) {
	item := appkit.GetNSStatusBarClass().SystemStatusBar().StatusItemWithLength(appkit.VariableStatusItemLength)
	p.item = appkit.NSStatusItemFromID(item.GetID())
	p.item.Retain()
	menu := appkit.NewNSMenu()
	defer menu.Release()
	menu.SetAutoenablesItems(false)
	p.reviewItem = menuAction(menu, "No pending request", "", func() {
		if r := p.current; r != nil {
			p.reveal(r.id)
		}
	})
	if extra != nil {
		menu.AddItem(appkit.GetNSMenuItemClass().SeparatorItem())
		extra(menu)
	}
	menu.AddItem(appkit.GetNSMenuItemClass().SeparatorItem())
	menuAction(menu, "Activity…", "", p.showActivity)
	menuAction(menu, "About "+p.name, "", p.showAbout)
	menu.AddItem(appkit.GetNSMenuItemClass().SeparatorItem())
	p.alertItem = menuAction(menu, "Use notifications", "", p.toggleAlerts)
	menuAction(menu, "Quit "+p.name, "q", p.quit)
	p.item.SetMenu(menu)
	p.updateMenu()

	mainMenu, appMenu, editMenu := appkit.NewNSMenu(), appkit.NewNSMenuWithTitle(p.name), appkit.NewNSMenuWithTitle("Edit")
	defer mainMenu.Release()
	defer appMenu.Release()
	defer editMenu.Release()
	menuAction(appMenu, "About "+p.name, "", p.showAbout)
	menuAction(appMenu, "Quit "+p.name, "q", p.quit)
	editMenu.AddItemWithTitleActionKeyEquivalent("Copy", objc.Sel("copy:"), "c")
	editMenu.AddItemWithTitleActionKeyEquivalent("Select All", objc.Sel("selectAll:"), "a")
	for _, submenu := range []appkit.NSMenu{appMenu, editMenu} {
		parent := mainMenu.AddItemWithTitleActionKeyEquivalent(submenu.Title(), 0, "")
		parent.SetSubmenu(submenu)
	}
	p.app.SetMainMenu(mainMenu)
	if p.useAlerts {
		p.notifications.refreshSettings()
	}
}

func (p *presenter) toggleAlerts() {
	p.useAlerts = !p.useAlerts
	foundation.GetUserDefaultsClass().StandardUserDefaults().SetBoolForKey(p.useAlerts, useNotificationsKey)
	if p.useAlerts {
		p.notifications.requestAuthorization(nil)
	} else if r := p.current; r != nil {
		p.reveal(r.id)
	}
	p.updateMenu()
}

func (p *presenter) updateMenu() {
	if p.alertItem.ID == 0 {
		return
	}
	title, symbol := "No pending request", "shield"
	if p.current != nil {
		title, symbol = "Review request…", "shield.fill"
	}
	button := p.item.Button()
	label := p.name + " — " + title
	button.SetAccessibilityLabel(label)
	button.SetToolTip(label)
	icon := appkit.NewNSImageWithSystemSymbolNameAccessibilityDescription(symbol, label)
	if icon.ID != 0 {
		icon.SetTemplate(true)
		button.SetImage(icon)
	} else {
		button.SetTitle(p.name)
	}
	p.reviewItem.SetTitle(title)
	p.reviewItem.SetEnabled(p.current != nil)
	p.alertItem.SetTitle("Use notifications")
	p.alertItem.SetState(appkit.NSControlStateValues.Off)
	if p.useAlerts {
		p.alertItem.SetState(appkit.NSControlStateValues.On)
		if p.alertStatus != notificationAlertsAvailable && p.alertStatus != "" {
			p.alertItem.SetTitle("Use notifications — " + string(p.alertStatus))
		}
	}
}
