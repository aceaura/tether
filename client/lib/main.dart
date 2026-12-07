import 'dart:io';

import 'package:material_ui/material_ui.dart';
import 'package:window_manager/window_manager.dart';

import 'agent/models.dart';
import 'services/elevation.dart';
import 'services/single_instance.dart';
import 'services/tray_service.dart';
import 'services/window_service.dart';
import 'state/agent_controller.dart';
import 'state/controller_controller.dart';
import 'state/session_manager.dart';
import 'theme.dart';
import 'ui/config_view.dart';
import 'ui/run_view.dart';
import 'ui/session_common.dart';
import 'ui/session_tabs_view.dart';
import 'ui/title_bar.dart';
import 'ui/toast.dart';

/// 会话管理页的最小窗口与默认尺寸；折叠高级选项的两种创建表单均完整可见。
const kDesktopMinSize = Size(1180, 800);

Future<void> main() async {
  WidgetsFlutterBinding.ensureInitialized();
  final window = WindowService();
  final manager = SessionManager(selfElevated: await probeElevated());

  final primary = await SingleInstance.acquire(onShow: window.show);
  if (!primary) {
    manager.dispose();
    exit(0);
  }

  Future<void> stopAll() async {
    for (final e in manager.sessions) {
      await manager.stop(e.id);
    }
    await Future<void>.delayed(const Duration(milliseconds: 400));
  }

  final tray = TrayService(
    manager: manager,
    onShow: window.show,
    onQuit: () async {
      await stopAll();
      exit(0);
    },
  );

  /// 关闭主窗口：任一会话存活时隐藏到托盘；否则停掉全部会话后退出。
  Future<void> handleClose() async {
    if (tray.degraded) {
      window.minimize();
      return;
    }
    if (manager.anyLive) {
      window.hide();
      return;
    }
    await stopAll();
    exit(0);
  }

  await window.init();
  _applyWindowBaseline();

  // 窗口标题反映会话数量与最严重状态（Requirement 6.5）。
  String lastTitle = '';
  void syncTitle() {
    final w = WindowManager.instance.getCurrent();
    if (w == null) return;
    final title = 'Tether Desktop · ${sessionSummary(manager)}';
    if (title == lastTitle) return;
    lastTitle = title;
    w.title = title;
  }

  await tray.init();
  manager.addListener(syncTitle);
  syncTitle();

  // 长期被控端会话自动重新启动；临时会话与控制端会话保持已停止（Requirement 1.6）。
  await manager.restore();

  runApp(TetherApp(
    sessions: manager,
    onClose: handleClose,
    onMinimize: window.minimize,
    onMaximize: window.toggleMaximize,
  ));

  WidgetsBinding.instance.addPostFrameCallback((_) {
    window.attachClose(handleClose);
  });
}

/// 统一最小窗口与默认尺寸，避免启动时先套用旧单角色页尺寸。
void _applyWindowBaseline() {
  final w = WindowManager.instance.getCurrent();
  if (w == null) return;
  w.minimumSize = kDesktopMinSize.toNative();
  w.setSize(kDesktopMinSize.toNative(), false);
  w.center();
}

class TetherApp extends StatefulWidget {
  const TetherApp({
    super.key,
    this.sessions,
    this.controller,
    this.side,
    this.onClose,
    this.onMinimize,
    this.onMaximize,
  });

  /// 多会话运行态；正式应用总是传它。
  final SessionManager? sessions;

  /// 单会话嵌入（冒烟测试 / 既有集成用例）：没有 [sessions] 时按旧的单角色体渲染。
  final AgentController? controller;
  final ControllerController? side;

  final VoidCallback? onClose;
  final VoidCallback? onMinimize;
  final VoidCallback? onMaximize;

  @override
  State<TetherApp> createState() => _TetherAppState();
}

class _TetherAppState extends State<TetherApp> {
  /// 创建页是否作为 tab 激活（取代旧的「会话 / 新建」两段切换）。
  final ValueNotifier<bool> _creating = ValueNotifier<bool>(false);
  final ValueNotifier<ClientRole?> _createRole = ValueNotifier<ClientRole?>(null);
  final ValueNotifier<String?> _selected = ValueNotifier<String?>(null);

  /// 草稿是否存在（与「是否选中」分离：切到其它会话后草稿 tab 保留）。
  final ValueNotifier<bool> _draftOpen = ValueNotifier<bool>(false);

  /// 草稿代次：每次新建草稿递增，创建页据此重置 State。
  int _draftSeq = 0;

  @override
  void initState() {
    super.initState();
    widget.sessions?.addListener(_ensureSelection);
    _ensureSelection();
  }

  @override
  void dispose() {
    widget.sessions?.removeListener(_ensureSelection);
    _creating.dispose();
    _createRole.dispose();
    _selected.dispose();
    _draftOpen.dispose();
    super.dispose();
  }

  /// 选中项失效时回落到第一条；零会话始终显示选中的新会话草稿。
  void _ensureSelection() {
    final m = widget.sessions;
    if (m == null) return;
    if (m.sessions.isEmpty) {
      _selected.value = null;
      if (!_draftOpen.value) {
        _draftSeq++;
        _createRole.value = null;
        _draftOpen.value = true;
      }
      _creating.value = true;
      return;
    }
    final cur = _selected.value;
    if (cur != null && m.byId(cur) != null) return;
    _selected.value = m.sessions.first.id;
  }

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      title: 'Tether Desktop',
      debugShowCheckedModeBanner: false,
      theme: buildTheme(),
      home: Scaffold(body: _shell()),
    );
  }

  Widget _shell() {
    final m = widget.sessions;
    if (m == null) return _legacyShell();
    return ValueListenableBuilder<bool>(
      valueListenable: _draftOpen,
      builder: (context, draftOpen, _) => ValueListenableBuilder<bool>(
      valueListenable: _creating,
      builder: (context, creating, _) => ValueListenableBuilder<ClientRole?>(
        valueListenable: _createRole,
        builder: (context, createRole, _) => ValueListenableBuilder<String?>(
          valueListenable: _selected,
          builder: (context, selected, _) => Column(
            children: [
              TitleBar(
                onClose: widget.onClose ?? () {},
                onMinimize: widget.onMinimize ?? () {},
                onMaximize: widget.onMaximize ?? () {},
                center: ListenableBuilder(
                  listenable: m,
                  builder: (context, _) => Text(sessionSummary(m),
                      key: const Key('title-summary'),
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: C.monoStyle(size: 11.5, color: C.dim)),
                ),
              ),
              Expanded(
                child: SessionTabsView(
                  manager: m,
                  selectedId: selected,
                  onSelect: (id) {
                    // 切到真实会话只取消草稿选中，不销毁草稿。
                    _creating.value = false;
                    _selected.value = id;
                    if (id == null) _ensureSelection();
                  },
                  creating: creating,
                  draftOpen: draftOpen,
                  draftRole: createRole,
                  draftSeq: _draftSeq,
                  onOpenCreate: () {
                    // 单草稿幂等：已有草稿时仅选中，不重置身份与表单。
                    if (!_draftOpen.value) {
                      _draftSeq++;
                      _createRole.value = null;
                      _draftOpen.value = true;
                    }
                    _creating.value = true;
                  },
                  onDiscardDraft: () {
                    _draftOpen.value = false;
                    _creating.value = false;
                    _createRole.value = null;
                    _ensureSelection();
                  },
                  onDraftRoleChanged: (role) => _createRole.value = role,
                  onCreated: (entry) {
                    // 创建成功：草稿原地变成真实会话 tab 并选中。
                    _selected.value = entry.id;
                    _creating.value = false;
                    _draftOpen.value = false;
                    _createRole.value = null;
                  },
                ),
              ),
            ],
          ),
        ),
      ),
      ),
    );
  }

  /// 单会话嵌入体（没有 [TetherApp.sessions]）：沿用旧的配置 / 运行两态。
  Widget _legacyShell() {
    final c = widget.controller;
    if (c == null) return const SizedBox.shrink();
    return Stack(
      children: [
        Column(
          children: [
            TitleBar(
              onClose: widget.onClose ?? () {},
              onMinimize: widget.onMinimize ?? () {},
              onMaximize: widget.onMaximize ?? () {},
            ),
            Expanded(
              child: ListenableBuilder(
                listenable: c,
                builder: (context, _) => c.state.status != SessionStatus.config
                    ? RunView(controller: c)
                    : ConfigView(controller: c),
              ),
            ),
          ],
        ),
        Positioned(
          right: 16,
          bottom: 16,
          child: ErrorToast(
            source: c,
            error: () => c.configError,
            clear: () => c.configError = null,
          ),
        ),
      ],
    );
  }
}
