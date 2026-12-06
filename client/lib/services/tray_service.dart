import 'dart:async';

import 'package:tray_manager/tray_manager.dart';

import '../agent/models.dart';
import '../state/session_manager.dart';
import '../ui/session_common.dart';

/// 托盘图标 + 菜单（Requirement 1.5 / 6.5 / 6.6）。
///
/// 由 [SessionManager] 驱动：菜单列出**全部会话**（状态 + 名称）并逐条提供
/// 停止 / 断开（未存活的会话给「启动」），另保留「显示主窗口」与
/// 「退出 Tether Desktop」。平台没有托盘时 [degraded] 为 true，关闭主窗口
/// 退化为最小化。
///
/// 坑：tray_manager 的菜单项必须**逐项** `addListener`，否则点击全部失效。
class TrayService {
  TrayService({required this.manager, required this.onShow, required this.onQuit});

  final SessionManager manager;
  final void Function() onShow;
  final Future<void> Function() onQuit;

  TrayIcon? _icon;
  Menu? _menu;
  final List<MenuItem> _items = [];
  bool degraded = false;
  String _lastIcon = '';
  String _lastTooltip = '';
  String _lastSignature = '';

  Future<void> init() async {
    if (!TrayManager.instance.isSupported()) {
      degraded = true;
      return;
    }
    final icon = TrayIcon.create();
    final menu = Menu.create();
    if (icon == null || menu == null) {
      degraded = true;
      return;
    }
    _icon = icon;
    _menu = menu;
    icon.setContextMenuTrigger(ContextMenuTrigger.rightClicked);
    icon.setTooltip('Tether Desktop');
    icon.addListener((event) {
      if (event is TrayIconDoubleClickedEvent || event is TrayIconClickedEvent) onShow();
    });
    icon.setVisible(true);
    manager.addListener(sync);
    _lastSignature = _signature();
    _rebuild();
    sync();
  }

  /// 停止监听（进程退出前可调用）。
  void dispose() => manager.removeListener(sync);

  /// 新增一个菜单项并挂上自己的点击监听。
  MenuItem? _add(String label, String action, {bool enabled = true}) {
    final menu = _menu;
    if (menu == null) return null;
    final item = MenuItem.createWithLabelAndType(label, MenuItemType.normal);
    if (item == null) return null;
    // 动作字符串在创建时就捕获：菜单重建后旧条目仍能完成自己的回调。
    item.addListener((event) {
      if (event is MenuItemClickedEvent) _handle(action);
    });
    item.isEnabled = enabled;
    menu.addItem(item);
    _items.add(item);
    return item;
  }

  void _handle(String action) {
    if (action == 'show') {
      onShow();
      return;
    }
    if (action == 'quit') {
      onQuit();
      return;
    }
    final i = action.indexOf(':');
    if (i < 0) return;
    final verb = action.substring(0, i);
    final id = action.substring(i + 1);
    switch (verb) {
      case 'stop':
        manager.stop(id);
      case 'start':
        manager.start(id);
    }
  }

  /// 只有会话清单的内容变了才重建菜单（每会话每秒都会 notify，不能每次重建）。
  String _signature() => manager.sessions
      .map((e) => '${e.id}|${e.status.name}|${displayName(e)}|${e.live}|${e.isAgent}')
      .join('\n');

  void _rebuild() {
    final menu = _menu;
    if (menu == null) return;
    final retired = List<MenuItem>.from(_items);
    _items.clear();
    menu.clear();

    for (final e in buildTrayEntries(manager)) {
      if (e.separatorBefore) menu.addSeparator();
      _add(e.label, e.action, enabled: e.enabled);
    }
    _icon?.setContextMenu(menu);

    // 旧条目延后释放：点击回调可能正在执行，条目必须活过自己的回调。
    if (retired.isNotEmpty) {
      Timer.run(() {
        for (final item in retired) {
          item.dispose();
        }
      });
    }
  }

  void sync() {
    final icon = _icon;
    if (icon == null) return;
    final worst = manager.worstStatus;
    final name = switch (worst) {
      SessionStatus.paired => 'tray-green.png',
      SessionStatus.starting || SessionStatus.pairing => 'tray.png',
      SessionStatus.retrying || SessionStatus.error => 'tray-red.png',
      _ => 'tray-grey.png',
    };
    if (name != _lastIcon) {
      final img = ImageAsset.fromAsset('assets/tray/$name');
      if (img != null) {
        icon.icon = img;
        _lastIcon = name;
      }
    }

    final tooltip = 'Tether Desktop · ${sessionSummary(manager)}';
    if (tooltip != _lastTooltip) {
      icon.setTooltip(tooltip);
      _lastTooltip = tooltip;
    }

    final signature = _signature();
    if (signature != _lastSignature) {
      _lastSignature = signature;
      _rebuild();
    }
  }
}
