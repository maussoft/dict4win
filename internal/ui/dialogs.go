//go:build windows

package ui

import (
	"github.com/maussoft/dict4win/internal/store"
	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/ui"
	"github.com/rodrigocfd/windigo/win"
	"github.com/rodrigocfd/windigo/x/cosh"
	"github.com/rodrigocfd/windigo/x/winsh"
)

// The dialogs have no visible owner. They belong to the hidden window,
// which is moved to the middle of the screen first, because windigo centres
// a dialog on its owner.

// owner returns the window that a new dialog or message belongs to: the
// innermost dialog that is open, or else the hidden window.
func (a *App) owner() ui.Parent {
	if n := len(a.modals); n > 0 {
		return a.modals[n-1]
	}
	// The monitor with the mouse pointer is where the user is looking.
	pt, _ := win.GetCursorPos()
	if mi, err := win.MonitorFromPoint(pt, co.MONITOR_DEFAULTTONEAREST).GetMonitorInfo(); err == nil {
		rc := mi.RcWork
		a.wnd.Hwnd().SetWindowPos(0, win.POINT{X: (rc.Left + rc.Right) / 2, Y: (rc.Top + rc.Bottom) / 2},
			win.SIZE{}, co.SWP_NOSIZE|co.SWP_NOZORDER|co.SWP_NOACTIVATE)
	}
	return a.wnd
}

// showModal shows a dialog of newModal and waits until it is closed.
func (a *App) showModal(wnd *ui.Modal) {
	a.blocked++
	a.modals = append(a.modals, wnd)
	wnd.ShowModal()
	a.modals = a.modals[:len(a.modals)-1]
	a.blocked--
}

// msgBox shows a message box and returns the button that closed it.
func (a *App) msgBox(text string, flags co.MB) co.ID {
	a.blocked++
	defer func() { a.blocked-- }()
	ret, _ := a.owner().Hwnd().MessageBox(text, appName, flags|co.MB_SETFOREGROUND)
	return ret
}

// hooks are what the update check and the download of a speech engine need
// of the program.
func (a *App) hooks() updateHooks {
	return updateHooks{
		version: a.version,
		owner:   func() ui.Parent { return a.owner() },
		modal:   func(o *ui.VarOptsModal) *ui.Modal { return newModal(a.owner(), o, 0) },
		msgBox:  a.msgBox,
		folder:  updateFolder,
		quit: func() { // the notes so far are saved
			a.abandonListening()
			a.wnd.Hwnd().DestroyWindow()
		},
	}
}

func closeModal(wnd *ui.Modal) { wnd.Hwnd().SendMessage(co.WM_CLOSE, 0, 0) }

func label(parent ui.Parent, text string, x, y, cx, cy int, style co.SS) *ui.Static {
	return ui.NewStatic(parent, ui.OptsStatic().Text(text).Position(ui.Dpi(x, y)).Size(ui.Dpi(cx, cy)).
		CtrlStyle(co.SS_LEFT|co.SS_NOPREFIX|style))
}

func okCancel(wnd *ui.Modal, okText string, x, y int) *ui.Button {
	ok := ui.NewButton(wnd, ui.OptsButton().Text(okText).Position(ui.Dpi(x, y)).
		CtrlId(uint16(co.ID_OK)).CtrlStyle(co.BS_DEFPUSHBUTTON))
	cancel := ui.NewButton(wnd, ui.OptsButton().Text("Cancel").Position(ui.Dpi(x+96, y)).
		CtrlId(uint16(co.ID_CANCEL)))
	cancel.On().BnClicked(func() { closeModal(wnd) })
	return ok
}

// chooseLanguage is the dialog with the languages of the engine. A
// language whose model is not there yet is downloaded after OK.
func (a *App) chooseLanguage() {
	e := a.engine
	langs := e.Languages()
	dir, _ := store.Dir(e)
	names := make([]string, len(langs))
	selected := 0
	for i, l := range langs {
		names[i] = l.Name
		if files, err := e.Files(l.Code); err == nil && dir != "" && len(store.Missing(dir, files)) == 0 {
			names[i] += "  (downloaded)"
		}
		if l.Code == a.cfg.Language {
			selected = i
		}
	}
	wnd := newModal(a.owner(), ui.OptsModal().Title(appName+" language").Size(ui.Dpi(420, 176)), 0)
	label(wnd, "The language that is spoken:", 14, 14, 392, 20, 0)
	combo := ui.NewComboBox(wnd, ui.OptsComboBox().Position(ui.Dpi(14, 38)).Width(ui.DpiX(392)).
		Texts(names...).Select(selected).CtrlStyle(co.CBS_DROPDOWNLIST))
	label(wnd, "Speech recognition by "+e.About()+". The model of a language is downloaded once.", 14, 72, 392, 40, 0)
	ok := okCancel(wnd, "OK", 214, 132)
	chosen := -1
	ok.On().BnClicked(func() {
		chosen = combo.SelectedIndex()
		closeModal(wnd)
	})
	wnd.On().WmCreate(func(_ ui.WmCreate) int {
		wnd.UiThread(func() { combo.Focus() })
		return 0
	})
	a.showModal(wnd)
	if chosen < 0 || chosen >= len(langs) || langs[chosen].Code == a.cfg.Language {
		return
	}
	a.cfg.Language = langs[chosen].Code
	a.saveSettings()
	a.refresh()
	a.ensureFiles(langs[chosen]) // now rather than at the first start
}

// chooseNotesFolder asks for the folder of the meeting notes.
func (a *App) chooseNotesFolder() {
	a.blocked++
	defer func() { a.blocked-- }()
	rel := win.NewOleReleaser()
	defer rel.Release()

	var fod *winsh.IFileOpenDialog
	if err := win.CoCreateInstance(rel, &cosh.CLSID_FileOpenDialog, nil, co.CLSCTX_INPROC_SERVER, &fod); err != nil {
		return
	}
	opts, _ := fod.GetOptions()
	_ = fod.SetOptions(opts | cosh.FOS_PICKFOLDERS | cosh.FOS_FORCEFILESYSTEM | cosh.FOS_PATHMUSTEXIST)
	_ = fod.SetTitle("Folder for the meeting notes")
	var folder *winsh.IShellItem
	if winsh.SHCreateItemFromParsingName(rel, a.notesFolder(), &folder) == nil {
		_ = fod.SetFolder(folder)
	}
	if ok, _ := fod.Show(a.owner().Hwnd()); !ok {
		return
	}
	item, err := fod.GetResult(rel)
	if err != nil {
		return
	}
	path, err := item.GetDisplayName(cosh.SIGDN_FILESYSPATH)
	if err != nil {
		return
	}
	a.cfg.NotesFolder = path
	a.saveSettings()
}
