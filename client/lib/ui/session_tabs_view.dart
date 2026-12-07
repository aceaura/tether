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
/// 暗色「＋」跟在最后一个 tab 后（随会话区滚动），点击长出或选中唯一
/// 「新会话」草稿 tab；有真实会话且草稿存在时隐藏，零会话时仍显示。× 丢弃，切走保留。
/// 索引「⌄」固定在条右端。零会话由上层始终保留选中的草稿。
class SessionTabsView extends StatefulWidget {
  const SessionTabsView({
    super.key,
    required this.manager,
    required this.selectedId,
    required this.onSelect,
    required this.creating,
    required this.draftOpen,
    required this.draftRole,
    required this.draftSeq,
    required this.onOpenCreate,
    required this.onDiscardDraft,
    required this.onCreated,
    required this.onDraftRoleChanged,
  });

  final SessionManager manager;
  final String? selectedId;
  final ValueChanged<String?> onSelect;

  /// 草稿存在且被选中（主体 = 创建页）。
  final bool creating;

  /// 草稿是否存在（切到其它会话后草稿 tab 仍留在条上）。
  final bool draftOpen;

  /// 草稿当前身份（null = 未选，中性色）；随表单内选择实时变化。
  final ClientRole? draftRole;

  /// 草稿代次：每次新建草稿递增，用于重置创建页 State。
  final int draftSeq;

  /// 常驻按钮 / 草稿 tab 点击：无草稿则长出，有则仅选中（幂等）。
  final VoidCallback onOpenCreate;
  final VoidCallback onDiscardDraft;
  final ValueChanged<SessionEntry> onCreated;
  final ValueChanged<ClientRole?> onDraftRoleChanged;

  @override
  State<SessionTabsView> createState() => _SessionTabsViewState();
}

class _SessionTabsViewState extends State<SessionTabsView> {
  final FocusNode _stripFocus = FocusNode(debugLabel: 'session-tabs');
  final FocusNode _detailFocus = FocusNode(debugLabel: 'session-detail');
  final ScrollController _tabScroll = ScrollController();
  final Map<String, GlobalKey> _tabKeys = {};
  final GlobalKey _draftKey = GlobalKey();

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

  /// 10 分钟内新建 >= 3 条：预算风险 warnbar（Requirement 5.2）。
  bool get _budgetRisk {
    final cutoff = DateTime.now().subtract(const Duration(minutes: 10));
    return widget.manager.sessions.where((e) => e.createdAt.isAfter(cutoff)).length >= 3;
  }

  @override
  void didUpdateWidget(covariant SessionTabsView oldWidget) {
    super.didUpdateWidget(oldWidget);
    // 草稿出现或被重新选中时，滚到末尾让草稿完整可见。
    if (widget.creating && widget.draftOpen && (!oldWidget.creating || !oldWidget.draftOpen)) {
      WidgetsBinding.instance.addPostFrameCallback((_) {
        final ctx = _draftKey.currentContext;
        if (ctx != null) Scrollable.ensureVisible(ctx, duration: const Duration(milliseconds: 120));
      });
    }
  }

  void _select(String? id) {
    widget.onSelect(id);
    if (!_stripFocus.hasFocus) _stripFocus.requestFocus();
    if (id == null) return;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      final ctx = _tabKeys[id]?.currentContext;
      if (ctx != null) Scrollable.ensureVisible(ctx, duration: const Duration(milliseconds: 120));
    });
  }

  /// 草稿在键盘导航里视为会话列表之后的最后一个位置。
  int get _navCount => widget.manager.sessions.length + (widget.draftOpen ? 1 : 0);

  void _selectNavIndex(int index) {
    final sessions = widget.manager.sessions;
    if (index >= sessions.length) {
      widget.onOpenCreate();
      if (!_stripFocus.hasFocus) _stripFocus.requestFocus();
    } else {
      _select(sessions[index].id);
    }
  }

  void _move(int delta) {
    if (_navCount == 0) return;
    final sessions = widget.manager.sessions;
    final cur = widget.creating ? sessions.length : sessions.indexWhere((e) => e.id == widget.selectedId);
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
          SessionStatusBar(entry: widget.creating ? null : _selected, creating: widget.creating),
        ],
      ),
    );
  }

  // ── tab 条 ──────────────────────────────────────────────────────────────

  Widget _strip() {
    final sessions = widget.manager.sessions;
    final empty = sessions.isEmpty;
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
                      Padding(
                        padding: const EdgeInsets.only(right: 6),
                        child: _tab(sessions[i], i),
                      ),
                    if (widget.draftOpen) _draftTab(sessions.length),
                    if (!widget.draftOpen || empty) _newButton(),
                  ],
                ),
              ),
            ),
          ),
          if (!empty) _indexButton(sessions),
        ],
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

  /// 「新会话」草稿 tab：序号 = 会话数 + 1，灰点，带 ×。
  /// 未选身份时名称 / 下划线为中性色，选定身份后跟随身份色。
  Widget _draftTab(int index) {
    final selected = widget.creating;
    final role = widget.draftRole;
    final accent = role == null ? C.faint : roleColor(role);
    return Semantics(
      button: true,
      selected: selected,
      label: '新会话',
      child: GestureDetector(
        key: const Key('session-tab-draft'),
        behavior: HitTestBehavior.opaque,
        onTap: widget.onOpenCreate,
        child: KHover(
          builder: (context, hovered) => Container(
            key: _draftKey,
            height: 40,
            padding: const EdgeInsets.symmetric(horizontal: 10),
            decoration: BoxDecoration(
              color: hovered && !selected ? C.hover : Colors.transparent,
              border: Border(
                bottom: BorderSide(color: selected ? accent : Colors.transparent, width: 2),
              ),
            ),
            child: Row(
              children: [
                Text('${index + 1}', style: C.monoStyle(size: 10, color: C.faint)),
                const SizedBox(width: 6),
                KDot(C.faint, size: 6),
                const SizedBox(width: 6),
                Text('新会话',
                    style: C.sansStyle(
                        size: 12.5,
                        color: selected ? accent : C.dim,
                        w: selected ? FontWeight.w600 : FontWeight.w400)),
                const SizedBox(width: 6),
                GestureDetector(
                  key: const Key('draft-discard'),
                  behavior: HitTestBehavior.opaque,
                  onTap: widget.onDiscardDraft,
                  child: Padding(
                    padding: const EdgeInsets.symmetric(horizontal: 2),
                    child: Text('×', style: C.monoStyle(size: 11, color: C.faint)),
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
      label: '${roleLabel(e.role)} ${displayName(e)} · ${statusLabel(e.status)}',
      child: GestureDetector(
        key: Key('session-tab-${e.id}'),
        behavior: HitTestBehavior.opaque,
        onTap: () => _select(e.id),
        child: KHover(
          builder: (context, hovered) => Container(
            key: key,
            height: 40,
            padding: const EdgeInsets.symmetric(horizontal: 10),
            decoration: BoxDecoration(
              color: hovered && !selected ? C.hover : Colors.transparent,
              border: Border(
                bottom: BorderSide(color: selected ? accent : Colors.transparent, width: 2),
              ),
            ),
            child: Row(
              children: [
                Text('${index + 1}', style: C.monoStyle(size: 10, color: C.faint)),
                const SizedBox(width: 6),
                KDot(statusColor(e.status), size: 6),
                const SizedBox(width: 6),
                ConstrainedBox(
                  constraints: const BoxConstraints(maxWidth: 150),
                  child: Text(displayName(e),
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: C.sansStyle(
                          size: 12.5,
                          color: selected ? accent : C.dim,
                          w: selected ? FontWeight.w600 : FontWeight.w400)),
                ),
                const SizedBox(width: 6),
                Text(modeBadgeText(e),
                    style: C.monoStyle(size: 10, color: e.effectiveLong ? C.green : C.amber)),
                if (!e.live) ...[
                  const SizedBox(width: 6),
                  Text('×', style: C.monoStyle(size: 11, color: C.faint)),
                ],
              ],
            ),
          ),
        ),
      ),
    );
  }

  /// 右固定索引：列出全部会话，点击即选中。
  Widget _indexButton(List<SessionEntry> sessions) {
    return SizedBox(
      width: 30,
      height: 40,
      child: PopupMenuButton<String>(
        key: const Key('session-index'),
        tooltip: '全部会话',
        padding: EdgeInsets.zero,
        onSelected: _select,
        itemBuilder: (context) => [
          for (final e in sessions)
            PopupMenuItem<String>(
              value: e.id,
              height: 32,
              child: Text('${roleLabel(e.role)} ${displayName(e)} · ${statusLabel(e.status)}',
                  style: C.monoStyle(size: 11.5, color: C.ink)),
            ),
        ],
        child: Container(
          alignment: Alignment.center,
          decoration: const BoxDecoration(border: Border(left: BorderSide(color: C.line))),
          child: Text('⌄', style: C.sansStyle(size: 12, color: C.dim)),
        ),
      ),
    );
  }

  // ── 主体 ────────────────────────────────────────────────────────────────

  Widget _body() {
    // 创建页放 IndexedStack 固定槽位：切到其它会话时保留表单 State（草稿不丢
    // 已填内容）；draftSeq 变化（丢弃后新建）才重置创建页。
    return IndexedStack(
      index: widget.creating ? 0 : 1,
      children: [
        if (widget.draftOpen)
          SessionCreateView(
            key: ValueKey('session-create-${widget.draftSeq}'),
            manager: widget.manager,
            initialRole: widget.draftRole,
            onRoleChanged: widget.onDraftRoleChanged,
            onCreated: widget.onCreated,
          )
        else
          const SizedBox.shrink(),
        _managementBody(),
      ],
    );
  }

  Widget _managementBody() {
    final e = _selected;
    if (e == null) {
      return Center(
        child: Text('在上方选择一个会话，查看状态卡与通讯日志。',
            key: const Key('detail-empty'), style: C.sansStyle(size: 12.5, color: C.dim)),
      );
    }
    final cooldown = cooldownText(e);
    final errorText = e.agent?.state.errorText ?? e.controller?.state.errorText ?? '';
    return Focus(
      focusNode: _detailFocus,
      child: Column(
        children: [
          _detailHead(e),
          if (cooldown != null) KWarnBar(cooldown, key: const Key('detail-cooldown')),
          if (e.status == SessionStatus.error && errorText.isNotEmpty)
            KWarnBar(errorText, key: const Key('detail-error'), bad: true),
          if (_budgetRisk)
            const KWarnBar('10 分钟内已连续创建多条会话，配额预算可能吃满；先停掉不再使用的会话。',
                key: Key('quota-risk')),
          Expanded(child: _detailBody(e)),
        ],
      ),
    );
  }

  Widget _detailHead(SessionEntry e) {
    final accent = roleColor(e.role);
    return Container(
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
            child: Text(displayName(e),
                key: const Key('detail-name'),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: C.sansStyle(size: 13, w: FontWeight.w600)),
          ),
          const SizedBox(width: 8),
          ModeBadge(entry: e),
          const SizedBox(width: 10),
          Expanded(
            child: Text(sessionMeta(e),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: C.monoStyle(size: 11, color: C.faint)),
          ),
          const SizedBox(width: 8),
          if (e.live)
            KBtn('重启', () => widget.manager.restart(e.id), key: const Key('detail-restart'))
          else
            KBtn('启动', () => widget.manager.start(e.id),
                key: const Key('detail-start'), kind: KBtnKind.role, roleColor: accent),
          if (!e.isAgent && e.sid.isNotEmpty && !e.live) ...[
            const SizedBox(width: 6),
            KBtn('按 sid 接管', () => widget.manager.attachBySid(e.sid, entryId: e.id),
                key: const Key('detail-attach')),
          ],
          const SizedBox(width: 6),
          KBtn('移除', () async {
            await widget.manager.remove(e.id);
            widget.onSelect(null);
          }, key: const Key('detail-remove'), kind: KBtnKind.danger),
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
      left = 'relay ${e.relay} · agent ${ver.isEmpty ? '—' : ver} · 关闭窗口将最小化到托盘';
    } else {
      left = 'relay ${e.relay.isEmpty ? '（本机配置）' : e.relay}'
          ' · 实际操作请用 tether-control CLI · 关闭窗口将最小化到托盘';
    }
    final errorText = e?.agent?.state.errorText ?? e?.controller?.state.errorText ?? '';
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
            child: Text(left,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: C.monoStyle(size: 11, color: C.faint)),
          ),
          if (e != null && e.status == SessionStatus.error && errorText.isNotEmpty) ...[
            Text(errorText,
                maxLines: 1, overflow: TextOverflow.ellipsis, style: C.monoStyle(size: 11, color: C.red)),
            const SizedBox(width: 10),
          ],
          Text('配额 hello 20/10min · pair 10/10min',
              key: const Key('quota-hint'), style: C.monoStyle(size: 11, color: C.faint)),
        ],
      ),
    );
  }
}