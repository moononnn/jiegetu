package main

// showGIFMask 给 GIF 录制亮出方角遮罩（压暗选区外，选区留洞），并把控制条提回最上。
// 录制范围仍用选区外的绿边框标出；遮罩只做压暗，跟视频录制的观感统一。
func (s *webShell) showGIFMask(session *webGIFSession) {
	if session == nil || session.display.Empty() {
		return
	}
	session.mu.Lock()
	win, closed := session.mask, session.closed
	session.mu.Unlock()
	if closed {
		return
	}
	if win == nil || win.IsDestroyed() {
		display := rectToFrameRect(session.display)
		roi := rectToFrameRect(session.roi)
		href, err := squareMaskURL(display, roi)
		if err != nil {
			return
		}
		created, err := openMaskWindow(display, roi, href)
		if err != nil {
			return
		}
		created.OnClosed(func() {
			session.mu.Lock()
			if session.mask == created {
				session.mask = nil
			}
			session.mu.Unlock()
		})
		session.mu.Lock()
		if session.closed || session.mask != nil {
			session.mu.Unlock()
			created.Update(func() { created.Destroy() })
			return
		}
		session.mask = created
		session.mu.Unlock()
		win = created
	} else if !win.IsVisible() {
		win.ShowInactive()
	}
	if bar := session.win; bar != nil && !bar.IsDestroyed() && bar != win {
		// 遮罩也是置顶窗，刚显示会压过控制条；再提一次让控制条留在最上面。
		bar.SetAlwaysOnTop(true)
	}
}

// destroyGIFMask 拆掉 GIF 录制遮罩；进预览、取消、保存都走这里。
func (s *webShell) destroyGIFMask(session *webGIFSession) {
	if session == nil {
		return
	}
	session.mu.Lock()
	win := session.mask
	session.mask = nil
	session.mu.Unlock()
	if win != nil && !win.IsDestroyed() {
		win.Update(func() {
			if !win.IsDestroyed() {
				win.Destroy()
			}
		})
	}
}
