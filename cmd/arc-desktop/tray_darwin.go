package main

import (
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
)

func bindTrayClicks(tray *mygo.Tray, menu *mygo.Menu, show func()) {
	// Why: AppKit tracks status-item menus in a nested event loop; guard against reentrant click callbacks.
	tracking := false
	tray.OnClick(func() {
		if !tracking {
			show()
		}
	})
	tray.OnRightClick(func() {
		if tracking {
			return
		}
		tracking = true
		defer func() { tracking = false }()
		defer cocoaPool()()

		app := cocoaClass("NSApplication").Send(objc.RegisterName("sharedApplication"))
		event := app.Send(objc.RegisterName("currentEvent"))
		content := event.Send(objc.RegisterName("window")).Send(objc.RegisterName("contentView"))
		button := clickedStatusButton(content)

		tray.SetMenu(menu)
		defer tray.SetMenu(nil)
		if button != 0 {
			// Why: On multi-display macOS setups, click events arrive on the clicked display's NSStatusBarButton copy; dispatch performClick there for native positioning.
			button.Send(objc.RegisterName("performClick:"), objc.ID(0))
		} else {
			// Why: macOS Accessibility actions can invoke tray clicks without a backing NSWindow event.
			tray.PopUpMenu()
		}
	})
}

func clickedStatusButton(view objc.ID) objc.ID {
	if objc.Send[bool](view, objc.RegisterName("isKindOfClass:"), cocoaClass("NSStatusBarButton")) &&
		objc.Send[objc.SEL](view, objc.RegisterName("action")) == objc.RegisterName("mygoTrayClicked:") {
		return view
	}
	children := view.Send(objc.RegisterName("subviews"))
	for i, count := uint(0), objc.Send[uint](children, objc.RegisterName("count")); i < count; i++ {
		if button := clickedStatusButton(children.Send(objc.RegisterName("objectAtIndex:"), i)); button != 0 {
			return button
		}
	}
	return 0
}
