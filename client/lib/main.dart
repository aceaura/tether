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

  runApp(
    TetherApp(
      sessions: manager,
      onClose: handleClose,
      onMinimize: window.minimize,
      onMaximize: window.toggleMaximize,
    ),
  );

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
  final ValueNotifier<List<SessionDraft>> _drafts =
      ValueNotifier<List<SessionDraft>>([]);
  final ValueNotifier<String?> _selectedDraft = ValueNotifier<String?>(null);
  final ValueNotifier<String?> _selected = ValueNotifier<String?>(null);

  int _draftSeq = 0;
  bool _exitRequested = false;

  @override
  void initState() {
    super.initState();
    final m = widget.sessions;
    m?.addListener(_ensureSelection);
    if (m == null) return;
    if (m.sessions.isEmpty) {
      _openDraft();
    } else {
      _selected.value = m.sessions.first.id;
    }
  }

  @override
  void dispose() {
    widget.sessions?.removeListener(_ensureSelection);
    _drafts.dispose();
    _selectedDraft.dispose();
    _selected.dispose();
    super.dispose();
  }

  void _openDraft() {
    final draft = SessionDraft(id: 'draft-${++_draftSeq}');
    _drafts.value = [..._drafts.value, draft];
    _selectedDraft.value = draft.id;
  }

  void _selectDraft(String id) {
    if (_drafts.value.any((d) => d.id == id)) _selectedDraft.value = id;
  }

  /// 真实会话被移除后选择相邻项；最后一个真实会话关闭后进入新建会话页。
  void _ensureSelection() {
    final m = widget.sessions;
    if (m == null) return;
    final selected = _selected.value;
    final draft = _selectedDraft.value;
    if (draft != null && _drafts.value.any((d) => d.id == draft)) return;
    if (selected != null && m.byId(selected) != null) return;
    if (m.sessions.isNotEmpty) {
      _selected.value = m.sessions.first.id;
      return;
    }
    _selected.value = null;
    if (_drafts.value.isNotEmpty) {
      _selectedDraft.value = _drafts.value.first.id;
      return;
    }
    _openDraft();
  }

  void _closeEmpty() {
    if (_exitRequested) return;
    _exitRequested = true;
    widget.onClose?.call();
  }

  void _discardDraft(String id) {
    final drafts = _drafts.value;
    final index = drafts.indexWhere((d) => d.id == id);
    if (index < 0) return;
    final remaining = [...drafts]..removeAt(index);
    _drafts.value = remaining;
    if (_selectedDraft.value == id) {
      _selectedDraft.value = null;
      if (remaining.isNotEmpty) {
        _selectedDraft.value =
            remaining[index.clamp(0, remaining.length - 1)].id;
      } else if (widget.sessions?.sessions.isNotEmpty ?? false) {
        _selected.value = _selected.value ?? widget.sessions!.sessions.first.id;
      }
    }
    if (remaining.isEmpty && (widget.sessions?.sessions.isEmpty ?? true)) {
      _closeEmpty();
    }
  }

  void _changeDraftRole(String id, ClientRole? role) {
    _drafts.value = [
      for (final draft in _drafts.value)
        if (draft.id == id) SessionDraft(id: draft.id, role: role) else draft,
    ];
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
    return ValueListenableBuilder<List<SessionDraft>>(
      valueListenable: _drafts,
      builder: (context, drafts, _) => ValueListenableBuilder<String?>(
        valueListenable: _selectedDraft,
        builder: (context, selectedDraft, _) => ValueListenableBuilder<String?>(
          valueListenable: _selected,
          builder: (context, selected, _) => Column(
            children: [
              TitleBar(
                onClose: widget.onClose ?? () {},
                onMinimize: widget.onMinimize ?? () {},
                onMaximize: widget.onMaximize ?? () {},
                center: ListenableBuilder(
                  listenable: m,
                  builder: (context, _) => Text(
                    sessionSummary(m),
                    key: const Key('title-summary'),
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: C.monoStyle(size: 11.5, color: C.dim),
                  ),
                ),
              ),
              Expanded(
                child: SessionTabsView(
                  manager: m,
                  selectedId: selected,
                  onSelect: (id) {
                    _selectedDraft.value = null;
                    _selected.value = id;
                    if (id == null) _ensureSelection();
                  },
                  drafts: drafts,
                  selectedDraftId: selectedDraft,
                  onSelectDraft: _selectDraft,
                  onOpenCreate: _openDraft,
                  onDiscardDraft: _discardDraft,
                  onDraftRoleChanged: _changeDraftRole,
                  onCreated: (draftId, entry) {
                    _drafts.value = _drafts.value
                        .where((d) => d.id != draftId)
                        .toList();
                    _selected.value = entry.id;
                    _selectedDraft.value = null;
                  },
                ),
              ),
            ],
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
