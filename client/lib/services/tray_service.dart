import 'package:tray_manager/tray_manager.dart';

import '../agent/models.dart';
import '../state/agent_controller.dart';
import '../state/agent_sessions.dart';
import '../state/controller_controller.dart';

/// Tray icon + menu (R6.2-R6.6). Where the platform has no tray the service
/// reports [degraded] and the app falls back to close = minimize. The menu
/// follows the active role: pair code / stop session for the agent, skill text
/// / disconnect for the controller.
class TrayService {
  TrayService({
    required this.agent,
    this.sessions,
    required this.side,
    required this.onShow,
    required this.onCopyPair,
    required this.onCopySkill,
    required this.onQuit,
  });

  final AgentController agent;
  final AgentSessions? sessions;
  final ControllerController? side;
  final void Function() onShow;
  final void Function() onCopyPair;
  final void Function() onCopySkill;
  final Future<void> Function() onQuit;

  TrayIcon? _icon;
  MenuItem? _statusItem;
  MenuItem? _copyItem;
  MenuItem? _stopItem;
  final Map<MenuItemId, String> _actions = {};
  bool degraded = false;
  ClientRole? _role;
  String _lastIcon = '';
  String _lastLabel = '';
  String _lastTooltip = '';
  String _lastCopy = '';
  String _lastStop = '';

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
    _statusItem = _add(menu, '状态: 选择角色', 'status');
    _statusItem?.isEnabled = false;
    menu.addSeparator();
    _add(menu, '显示主窗口', 'show');
    _copyItem = _add(menu, '复制配对码', 'copy');
    _stopItem = _add(menu, '停止会话', 'stop');
    menu.addSeparator();
    _add(menu, '退出 Tether Desktop', 'quit');
    icon.setContextMenu(menu);
    icon.setContextMenuTrigger(ContextMenuTrigger.rightClicked);
    icon.setTooltip('Tether Desktop');
    icon.addListener((event) {
      if (event is TrayIconDoubleClickedEvent || event is TrayIconClickedEvent) onShow();
    });
    icon.setVisible(true);
    (sessions ?? agent).addListener(sync);
    side?.addListener(sync);
    sync();
  }

  void setRole(ClientRole? role) {
    _role = role;
    sync();
  }

  /// Item clicks arrive on the item's own listener; the menu only reports
  /// open/close.
  MenuItem? _add(Menu menu, String label, String action) {
    final item = MenuItem.createWithLabelAndType(label, MenuItemType.normal);
    if (item == null) return null;
    _actions[item.id] = action;
    item.addListener((event) {
      if (event is MenuItemClickedEvent) _handle(_actions[event.itemId]);
    });
    menu.addItem(item);
    return item;
  }

  bool get _isController => _role == ClientRole.controller && side != null;

  void _handle(String? action) {
    switch (action) {
      case 'show':
        onShow();
      case 'copy':
        if (_isController) {
          onCopySkill();
        } else {
          onCopyPair();
        }
      case 'stop':
        if (_isController) {
          side!.disconnect();
        } else if (sessions != null) {
          sessions!.stop();
        } else {
          agent.stop();
        }
      case 'quit':
        onQuit();
    }
  }

  void sync() {
    final icon = _icon;
    if (icon == null) return;
    final e = sessions?.elevated;
    final status = _isController
        ? side!.state.status
        : (e != null && e.live && !agent.live ? e.state.status : agent.state.status);
    final name = switch (status) {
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

    final detail = switch (_role) {
      ClientRole.controller => side!.state.sessionName,
      ClientRole.agent => (sessions?.current ?? agent).state.pairCode,
      null => '',
    };
    final showDetail = _role == ClientRole.controller
        ? status == SessionStatus.paired || status == SessionStatus.pairing
        : status == SessionStatus.pairing || status == SessionStatus.paired;
    final label = _role == null
        ? '状态: 选择角色'
        : '状态: ${statusLabel(status)}${showDetail && detail.isNotEmpty ? ' · $detail' : ''}';
    if (label != _lastLabel) {
      _statusItem?.label = label;
      _lastLabel = label;
    }

    final copy = _isController ? '复制 skill 文本' : '复制配对码';
    if (copy != _lastCopy) {
      _copyItem?.label = copy;
      _lastCopy = copy;
    }
    final stop = _isController ? '断开连接' : '停止会话';
    if (stop != _lastStop) {
      _stopItem?.label = stop;
      _lastStop = stop;
    }

    final tooltip = _role == null ? 'Tether Desktop' : 'Tether Desktop · ${statusLabel(status)}';
    if (tooltip != _lastTooltip) {
      icon.setTooltip(tooltip);
      _lastTooltip = tooltip;
    }
  }

  static String statusLabel(SessionStatus s) => switch (s) {
        SessionStatus.config => '未启动',
        SessionStatus.starting => '连接中',
        SessionStatus.pairing => '等待配对',
        SessionStatus.retrying => '重连中',
        SessionStatus.paired => '已配对',
        SessionStatus.stopping => '停止中',
        SessionStatus.stopped => '已停止',
        SessionStatus.error => '异常',
      };
}
