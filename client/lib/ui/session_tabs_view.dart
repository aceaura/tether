import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../agent/models.dart';
import '../state/session_manager.dart';
import '../theme.dart';
import 'controller_run_view.dart';
import 'format.dart';
import 'kit.dart';
import 'run_view.dart';
import 'session_common.dart';
import 'session_create_view.dart';

/// 会话管理页（session-tabs-v1 Requirement 1 / 3 / 4 / 5）：顶部单行 tab 条，
/// 日志左主位 + 状态卡右栏，底部 26px 状态条。
///
/// 暗色「＋」永远跟在最后一个 tab 后（含草稿，随会话区滚动），点击新增独立
/// 「新会话」草稿 tab。× 丢弃，切走保留；最后一个真实会话关闭后进入创建页，
/// 没有真实会话时关闭最后一个草稿才退出程序。
/// 索引「⌄」固定在条右端。零会话由上层保留一个初始草稿。
class SessionDraft {
  const SessionDraft({required this.id, this.role});

  final String id;
  final ClientRole? role;
}

class SessionTabsView extends StatefulWidget {
  const SessionTabsView({
    super.key,
    required this.manager,
    required this.selectedId,
    required this.onSelect,
    required this.drafts,
    required this.selectedDraftId,
    required this.onSelectDraft,
    required this.onOpenCreate,
    required this.onDiscardDraft,
    required this.onCreated,
    required this.onDraftRoleChanged,
  });

  final SessionManager manager;
  final String? selectedId;
  final ValueChanged<String?> onSelect;
  final List<SessionDraft> drafts;
  final String? selectedDraftId;
  final ValueChanged<String> onSelectDraft;

  bool get creating => selectedDraftId != null;

  /// 常驻按钮：始终新增一个独立草稿。
  final VoidCallback onOpenCreate;
  final ValueChanged<String> onDiscardDraft;
  final void Function(String draftId, SessionEntry entry) onCreated;
  final void Function(String draftId, ClientRole? role) onDraftRoleChanged;

  @override
  State<SessionTabsView> createState() => _SessionTabsViewState();
}

class _SessionTabsViewState extends State<SessionTabsView> {
  final FocusNode _stripFocus = FocusNode(debugLabel: 'session-tabs');
  final FocusNode _detailFocus = FocusNode(debugLabel: 'session-detail');
  final ScrollController _tabScroll = ScrollController();
  final Map<String, GlobalKey> _tabKeys = {};
  final Map<String, GlobalKey> _draftKeys = {};
  final Set<String> _pendingActions = {};

  @override
  void dispose() {
    _stripFocus.dispose();
    _detailFocus.dispose();
    _tabScroll.dispose();
    super.dispose();
  }

  SessionEntry? get _selected {
    final id = widget.selectedId;
    if (id == null) return null;
    return widget.manager.byId(id);
  }

  /// 10 分钟内新建 >= 30 条：预算风险 warnbar（Requirement 5.2）。
  bool get _budgetRisk {
    final cutoff = DateTime.now().subtract(const Duration(minutes: 10));
    return widget.manager.sessions
            .where((e) => e.createdAt.isAfter(cutoff))
            .length >=
        30;
  }

  @override
  void didUpdateWidget(covariant SessionTabsView oldWidget) {
    super.didUpdateWidget(oldWidget);
    // 新建或重新选中草稿时，滚到对应标签。
    final id = widget.selectedDraftId;
    if (id != null && id != oldWidget.selectedDraftId) {
      WidgetsBinding.instance.addPostFrameCallback((_) {
        final ctx = _draftKeys[id]?.currentContext;
        if (ctx != null) {
          Scrollable.ensureVisible(
            ctx,
            duration: const Duration(milliseconds: 120),
          );
        }
      });
    }
  }

  void _select(String? id) {
    widget.onSelect(id);
    if (!_stripFocus.hasFocus) _stripFocus.requestFocus();
    if (id == null) return;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      final ctx = _tabKeys[id]?.currentContext;
      if (ctx != null) {
        Scrollable.ensureVisible(
          ctx,
          duration: const Duration(milliseconds: 120),
        );
      }
    });
  }

  bool _removeEnabled(SessionEntry e) =>
      e.status != SessionStatus.stopping && !_pendingActions.contains(e.id);

  Future<void> _runAction(
    SessionEntry e,
    Future<void> Function() action,
  ) async {
    if (_pendingActions.contains(e.id)) return;
    setState(() => _pendingActions.add(e.id));
    try {
      await action();
    } finally {
      _pendingActions.remove(e.id);
      if (mounted) setState(() {});
    }
  }

  Future<void> _remove(SessionEntry e) async {
    if (!_removeEnabled(e)) return;
    final wasSelected = e.id == widget.selectedId && !widget.creating;
    await _runAction(e, () async {
      await widget.manager.remove(e.id);
      if (wasSelected) widget.onSelect(null);
    });
  }

  /// 草稿按顺序排在真实会话之后，共同参与键盘导航。
  int get _navCount => widget.manager.sessions.length + widget.drafts.length;

  void _selectNavIndex(int index) {
    final sessions = widget.manager.sessions;
    if (index >= sessions.length) {
      widget.onSelectDraft(widget.drafts[index - sessions.length].id);
      if (!_stripFocus.hasFocus) _stripFocus.requestFocus();
    } else {
      _select(sessions[index].id);
    }
  }

  void _move(int delta) {
    if (_navCount == 0) return;
    final sessions = widget.manager.sessions;
    final draftIndex = widget.drafts.indexWhere(
      (d) => d.id == widget.selectedDraftId,
    );
    final cur = draftIndex >= 0
        ? sessions.length + draftIndex
        : sessions.indexWhere((e) => e.id == widget.selectedId);
    final next = cur < 0 ? 0 : (cur + delta).clamp(0, _navCount - 1);
    _selectNavIndex(next);
  }

  void _edge(bool first) {
    if (_navCount == 0) return;
    _selectNavIndex(first ? 0 : _navCount - 1);
  }

  KeyEventResult _onKey(FocusNode node, KeyEvent event) {
    if (event is! KeyDownEvent) return KeyEventResult.ignored;
    switch (event.logicalKey) {
      case LogicalKeyboardKey.arrowLeft:
        _move(-1);
        return KeyEventResult.handled;
      case LogicalKeyboardKey.arrowRight:
        _move(1);
        return KeyEventResult.handled;
      case LogicalKeyboardKey.home:
        _edge(true);
        return KeyEventResult.handled;
      case LogicalKeyboardKey.end:
        _edge(false);
        return KeyEventResult.handled;
      case LogicalKeyboardKey.enter:
      case LogicalKeyboardKey.numpadEnter:
        _detailFocus.requestFocus();
        return KeyEventResult.handled;
    }
    return KeyEventResult.ignored;
  }

  @override
  Widget build(BuildContext context) {
    return ListenableBuilder(
      listenable: widget.manager,
      builder: (context, _) => Column(
        children: [
          _strip(),
          Expanded(child: _body()),
          SessionStatusBar(
            entry: widget.creating ? null : _selected,
            creating: widget.creating,
          ),
        ],
      ),
    );
  }

  // ── tab 条 ──────────────────────────────────────────────────────────────

  Widget _strip() {
    final sessions = widget.manager.sessions;
    return Container(
      height: 40,
      decoration: const BoxDecoration(
        color: C.panel,
        border: Border(bottom: BorderSide(color: C.line)),
      ),
      child: Row(
        children: [
          Expanded(
            child: Focus(
              focusNode: _stripFocus,
              onKeyEvent: _onKey,
              child: SingleChildScrollView(
                controller: _tabScroll,
                scrollDirection: Axis.horizontal,
                child: Row(
                  children: [
                    for (var i = 0; i < sessions.length; i++)
                      _tab(sessions[i], i),
                    for (var i = 0; i < widget.drafts.length; i++)
                      _draftTab(widget.drafts[i], sessions.length + i),
                    _newButton(),
                  ],
                ),
              ),
            ),
          ),
        ],
      ),
    );
  }

  BoxDecoration _tabDecoration({
    required bool selected,
    required bool hovered,
    required Color accent,
  }) {
    return BoxDecoration(
      color: selected ? C.panel2 : (hovered ? C.hover : C.panel),
      border: Border(
        right: const BorderSide(color: C.line),
        bottom: BorderSide(
          color: selected ? accent : C.line,
          width: selected ? 2 : 1,
        ),
      ),
    );
  }

  /// 最后一个 tab 后的暗色新建入口：不是 tab、不参与选中语义。
  Widget _newButton() {
    return Semantics(
      button: true,
      label: '新建会话',
      child: GestureDetector(
        key: const Key('new-session-button'),
        behavior: HitTestBehavior.opaque,
        onTap: widget.onOpenCreate,
        child: KHover(
          builder: (context, hovered) => Container(
            width: 40,
            height: 40,
            color: hovered ? C.hover : Colors.transparent,
            alignment: Alignment.center,
            child: Text('＋', style: C.sansStyle(size: 17, color: C.dim)),
          ),
        ),
      ),
    );
  }

  /// 独立「新会话」草稿 tab：灰点，带 ×；名称 / 下划线跟随自己的身份。
  Widget _draftTab(SessionDraft draft, int index) {
    final selected = widget.selectedDraftId == draft.id;
    final accent = draft.role == null ? C.faint : roleColor(draft.role!);
    final key = _draftKeys.putIfAbsent(draft.id, () => GlobalKey());
    return Semantics(
      button: true,
      selected: selected,
      label: '新会话',
      child: GestureDetector(
        key: Key('session-tab-${draft.id}'),
        behavior: HitTestBehavior.opaque,
        onTap: () => widget.onSelectDraft(draft.id),
        child: KHover(
          builder: (context, hovered) => Container(
            key: key,
            height: 40,
            padding: const EdgeInsets.symmetric(horizontal: 10),
            decoration: _tabDecoration(
              selected: selected,
              hovered: hovered,
              accent: accent,
            ),
            child: Row(
              children: [
                Text(
                  '${index + 1}',
                  style: C.monoStyle(size: 10, color: C.faint),
                ),
                const SizedBox(width: 6),
                KDot(C.faint, size: 6),
                const SizedBox(width: 6),
                Text(
                  '新会话',
                  style: C.sansStyle(
                    size: 12.5,
                    color: selected ? accent : C.dim,
                    w: selected ? FontWeight.w600 : FontWeight.w400,
                  ),
                ),
                const SizedBox(width: 8),
                GestureDetector(
                  key: Key('draft-discard-${draft.id}'),
                  behavior: HitTestBehavior.opaque,
                  onTap: () => widget.onDiscardDraft(draft.id),
                  child: Padding(
                    padding: const EdgeInsets.symmetric(horizontal: 4),
                    child: Text(
                      '×',
                      style: C.monoStyle(size: 14, color: C.dim),
                    ),
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }

  Widget _tab(SessionEntry e, int index) {
    final selected = e.id == widget.selectedId && !widget.creating;
    final accent = roleColor(e.role);
    final key = _tabKeys.putIfAbsent(e.id, () => GlobalKey());
    return Semantics(
      button: true,
      selected: selected,
      label:
          '${roleLabel(e.role)} ${displayName(e)} · ${statusLabel(e.status)}',
      child: GestureDetector(
        key: Key('session-tab-${e.id}'),
        behavior: HitTestBehavior.opaque,
        onTap: () => _select(e.id),
        child: KHover(
          builder: (context, hovered) => Container(
            key: key,
            height: 40,
            padding: const EdgeInsets.symmetric(horizontal: 10),
            decoration: _tabDecoration(
              selected: selected,
              hovered: hovered,
              accent: accent,
            ),
            child: Row(
              children: [
                Text(
                  '${index + 1}',
                  style: C.monoStyle(size: 10, color: C.faint),
                ),
                const SizedBox(width: 6),
                KDot(statusColor(e.status), size: 6),
                const SizedBox(width: 6),
                ConstrainedBox(
                  constraints: const BoxConstraints(maxWidth: 150),
                  child: Text(
                    displayName(e),
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: C.sansStyle(
                      size: 12.5,
                      color: selected ? accent : C.dim,
                      w: selected ? FontWeight.w600 : FontWeight.w400,
                    ),
                  ),
                ),
                const SizedBox(width: 6),
                Text(
                  modeBadgeText(e),
                  style: C.monoStyle(
                    size: 10,
                    color: switch (e.effectiveLong) {
                      null => C.dim,
                      true => C.green,
                      false => C.amber,
                    },
                  ),
                ),
                const SizedBox(width: 8),
                Semantics(
                  button: true,
                  enabled: _removeEnabled(e),
                  label: '关闭会话 ${displayName(e)}',
                  child: GestureDetector(
                    key: Key('session-close-${e.id}'),
                    behavior: HitTestBehavior.opaque,
                    onTap: _removeEnabled(e) ? () => _remove(e) : null,
                    child: Opacity(
                      opacity: _removeEnabled(e) ? 1 : 0.45,
                      child: Padding(
                        padding: const EdgeInsets.symmetric(horizontal: 4),
                        child: Text(
                          '×',
                          style: C.monoStyle(size: 14, color: C.dim),
                        ),
                      ),
                    ),
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }

  // ── 主体 ────────────────────────────────────────────────────────────────

  Widget _body() {
    // 每个草稿占独立槽位：切换标签保留各自身份与已填表单。
    final selectedDraft = widget.drafts.indexWhere(
      (d) => d.id == widget.selectedDraftId,
    );
    return IndexedStack(
      index: selectedDraft >= 0 ? selectedDraft : widget.drafts.length,
      children: [
        for (final draft in widget.drafts)
          SessionCreateView(
            key: ValueKey('session-create-${draft.id}'),
            manager: widget.manager,
            initialRole: draft.role,
            onRoleChanged: (role) => widget.onDraftRoleChanged(draft.id, role),
            onCreated: (entry) => widget.onCreated(draft.id, entry),
          ),
        _managementBody(),
      ],
    );
  }

  Widget _managementBody() {
    final e = _selected;
    if (e == null) {
      return Center(
        child: Text(
          '在上方选择一个会话，查看状态卡与通讯日志。',
          key: const Key('detail-empty'),
          style: C.sansStyle(size: 12.5, color: C.dim),
        ),
      );
    }
    final cooldown = cooldownText(e);
    final errorText =
        e.agent?.state.errorText ?? e.controller?.state.errorText ?? '';
    return Focus(
      focusNode: _detailFocus,
      child: Column(
        children: [
          _detailHead(e),
          if (cooldown != null)
            KWarnBar(cooldown, key: const Key('detail-cooldown')),
          if (e.status == SessionStatus.error && errorText.isNotEmpty)
            KWarnBar(errorText, key: const Key('detail-error'), bad: true),
          if (_budgetRisk)
            const KWarnBar(
              '10 分钟内已连续创建多条会话，配额预算可能吃满；先停掉不再使用的会话。',
              key: Key('quota-risk'),
            ),
          Expanded(child: _detailBody(e)),
        ],
      ),
    );
  }

  Widget _detailHead(SessionEntry e) {
    return Container(
      key: const Key('detail-head'),
      padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 8),
      decoration: const BoxDecoration(
        color: C.panel,
        border: Border(bottom: BorderSide(color: C.line)),
      ),
      child: Row(
        children: [
          RoleBadge(role: e.role),
          const SizedBox(width: 8),
          Flexible(
            flex: 0,
            child: Text(
              displayName(e),
              key: const Key('detail-name'),
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: C.sansStyle(size: 13, w: FontWeight.w600),
            ),
          ),
          const SizedBox(width: 8),
          ModeBadge(entry: e),
          const SizedBox(width: 10),
          Expanded(
            child: Text(
              sessionMeta(e),
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: C.monoStyle(size: 11, color: C.faint),
            ),
          ),
          const SizedBox(width: 8),
          KBtn(
            '移除',
            _removeEnabled(e) ? () => _remove(e) : null,
            key: const Key('detail-remove'),
            kind: KBtnKind.danger,
          ),
        ],
      ),
    );
  }

  Widget _detailBody(SessionEntry e) {
    final a = e.agent;
    if (a != null) return RunView(controller: a);
    final c = e.controller;
    if (c != null) return ControllerRunView(controller: c);
    return Center(
      child: Text('该会话还没有运行期实例。', style: C.sansStyle(size: 12.5, color: C.dim)),
    );
  }
}

/// 底部 26px 状态条（Requirement 3.4 / 4.5 / 5.1）：左段 relay / 版本 / 关闭行为，
/// 右段配额常量。
class SessionStatusBar extends StatelessWidget {
  const SessionStatusBar({super.key, this.entry, this.creating = false});

  final SessionEntry? entry;
  final bool creating;

  @override
  Widget build(BuildContext context) {
    final e = entry;
    final String left;
    if (creating) {
      left = '新建会话 · 创建只建条目，不会自动启动';
    } else if (e == null) {
      left = '还没有会话 · 关闭窗口将退出 Tether Desktop';
    } else if (e.isAgent) {
      final ver = e.agent?.state.agentVersion ?? '';
      left =
          'relay ${e.relay} · agent ${ver.isEmpty ? '—' : ver} · 关闭窗口将最小化到托盘';
    } else {
      left =
          'relay ${e.relay.isEmpty ? '（本机配置）' : e.relay}'
          ' · 实际操作请用 tether-control CLI · 关闭窗口将最小化到托盘';
    }
    final errorText =
        e?.agent?.state.errorText ?? e?.controller?.state.errorText ?? '';
    return Container(
      height: 26,
      padding: const EdgeInsets.symmetric(horizontal: 14),
      decoration: const BoxDecoration(
        color: C.panel,
        border: Border(top: BorderSide(color: C.line)),
      ),
      child: Row(
        children: [
          Expanded(
            child: Text(
              left,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: C.monoStyle(size: 11, color: C.faint),
            ),
          ),
          if (e != null &&
              e.status == SessionStatus.error &&
              errorText.isNotEmpty) ...[
            Text(
              errorText,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: C.monoStyle(size: 11, color: C.red),
            ),
            const SizedBox(width: 10),
          ],
          Text(
            '配额 hello 200/10min · pair 100/10min',
            key: const Key('quota-hint'),
            style: C.monoStyle(size: 11, color: C.faint),
          ),
        ],
      ),
    );
  }
}
