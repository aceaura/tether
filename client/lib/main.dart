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
import 'ui/session_create_view.dart';
import 'ui/session_list_view.dart';
import 'ui/title_bar.dart';
import 'ui/toast.dart';

/// 会话管理页需要的最小窗口尺寸（design.md 尺寸：1060×700 → 1180×720）。
const kDesktopMinSize = Size(1180, 720);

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

/// 会话管理页比单角色页更宽：最小窗口与默认尺寸都是 1180×720。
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
  /// 0 = 会话管理页，1 = 会话创建页。
  final ValueNotifier<int> _page = ValueNotifier<int>(0);
  final ValueNotifier<String?> _selected = ValueNotifier<String?>(null);

  @override
  void initState() {
    super.initState();
    widget.sessions?.addListener(_ensureSelection);
    _ensureSelection();
  }

  @override
  void dispose() {
    widget.sessions?.removeListener(_ensureSelection);
    _page.dispose();
    _selected.dispose();
    super.dispose();
  }

  /// 选中项失效（被移除 / 清单为空）时回落到第一条。
  void _ensureSelection() {
    final m = widget.sessions;
    if (m == null) return;
    final cur = _selected.value;
    if (cur != null && m.byId(cur) != null) return;
    _selected.value = m.sessions.isEmpty ? null : m.sessions.first.id;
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
    return ValueListenableBuilder<int>(
      valueListenable: _page,
      builder: (context, page, _) => Stack(
        children: [
          Column(
            children: [
              TitleBar(
                onClose: widget.onClose ?? () {},
                onMinimize: widget.onMinimize ?? () {},
                onMaximize: widget.onMaximize ?? () {},
                center: _PageSwitch(page: page, onChanged: (v) => _page.value = v),
              ),
              Expanded(
                child: page == 0
                    ? ValueListenableBuilder<String?>(
                        valueListenable: _selected,
                        builder: (context, selected, _) => SessionListView(
                          manager: m,
                          selectedId: selected,
                          onSelect: (id) => _selected.value = id,
                          onNew: () => _page.value = 1,
                        ),
                      )
                    : SessionCreateView(
                        manager: m,
                        onCreated: (entry) {
                          _selected.value = entry.id;
                          _page.value = 0;
                        },
                      ),
              ),
            ],
          ),
        ],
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

/// 标题栏右侧的两段切换：「会话」/「新建」。
class _PageSwitch extends StatelessWidget {
  const _PageSwitch({required this.page, required this.onChanged});

  final int page;
  final ValueChanged<int> onChanged;

  @override
  Widget build(BuildContext context) {
    return Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        _seg('page-sessions', '会话', page == 0, () => onChanged(0)),
        const SizedBox(width: 6),
        _seg('page-new', '新建', page == 1, () => onChanged(1)),
      ],
    );
  }

  Widget _seg(String key, String label, bool on, VoidCallback tap) => GestureDetector(
        key: Key(key),
        onTap: tap,
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 3),
          decoration: BoxDecoration(
            color: on ? C.cyanDk : Colors.transparent,
            border: Border.all(color: on ? C.cyan : C.line2),
            borderRadius: BorderRadius.circular(4),
          ),
          child: Text(label,
              style: C.sansStyle(
                  size: 12, color: on ? C.cyan : C.dim, w: on ? FontWeight.w600 : FontWeight.w400)),
        ),
      );
}
