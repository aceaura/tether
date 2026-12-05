import 'dart:io' show Platform;
import 'dart:ui' show Rect, Size;

import 'package:window_manager/window_manager.dart';

/// Window baseline (R1.5/R6.1): min 720x520, default 1060x700, custom title
/// bar on Windows/Linux, and close requests routed to the app instead of
/// ending the process.
class WindowService {
  Window? get _w => WindowManager.instance.getCurrent();
  Rect? _saved;

  Future<void> init() async {
    final w = _w;
    if (w == null) return;
    w.title = 'Tether Desktop';
    w.minimumSize = const Size(720, 520).toNative();
    w.setSize(const Size(1060, 700).toNative(), false);
    w.center();
    if (!Platform.isMacOS) w.titleBarStyle = TitleBarStyle.hidden;
    w.show();
  }

  /// Cancels the platform close request and hands the decision to [onClose].
  ///
  /// nativeapi intercepts `SC_CLOSE` (title bar button, Alt+F4, taskbar close)
  /// but not a raw `WM_CLOSE`, which destroys the window and ends the process.
  void attachClose(Future<void> Function() onClose) {
    _w?.addListener((event) {
      if (event is! WindowCloseRequestedEvent) return;
      event.request.cancel();
      onClose();
    });
  }

  void hide() {
    final w = _w;
    if (w == null) return;
    _saved = w.bounds.toRect();
    w.hide();
  }

  void show() {
    final w = _w;
    if (w == null) return;
    w.show();
    final b = _saved;
    if (b != null) w.bounds = b.toNative();
    w.focus();
  }

  void minimize() => _w?.minimize();

  void toggleMaximize() {
    final w = _w;
    if (w == null) return;
    if (w.isMaximized) {
      w.unmaximize();
    } else {
      w.maximize();
    }
  }
}
