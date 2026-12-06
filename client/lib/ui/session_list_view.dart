import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../state/session_manager.dart';
import '../theme.dart';
import 'controller_run_view.dart';
import 'run_view.dart';
import 'session_common.dart';

/// 窄于该宽度时详情区折叠为下方分栏（design.md 尺寸）。
const kSessionDetailBreakpoint = 1180.0;

/// 会话清单宽度（宽屏布局下左侧一栏）。
const kSessionListWidth = 420.0;

/// 会话管理页（Requirement 1.1 / 1.3 / 1.4 / 1.9 / 3.7）：
/// 左侧会话清单（身份 / 名称 / 状态 / 模式徽标 / relay / sid8 / 运行时长），
/// 右侧详情区复用现有 [RunView] / [ControllerRunView]（状态轨 + COMM LOG）。
///
/// 行内只留**一个**主操作（存活 = 停止 / 断开，未存活 = 启动），其余动作收进详情区。
class SessionListView extends StatefulWidget {
  const SessionListView({
    super.key,
    required this.manager,
    required this.selectedId,
    required this.onSelect,
    required this.onNew,
  });

  final SessionManager manager;

  /// 当前选中的会话 id；null 时由调用方决定（通常自动选中第一条）。
  final String? selectedId;
  final ValueChanged<String?> onSelect;
  final VoidCallback onNew;

  @override
  State<SessionListView> createState() => _SessionListViewState();
}

class _SessionListViewState extends State<SessionListView> {
  final FocusNode _listFocus = FocusNode(debugLabel: 'session-list');
  final FocusNode _detailFocus = FocusNode(debugLabel: 'session-detail');

  @override
  void dispose() {
    _listFocus.dispose();
    _detailFocus.dispose();
    super.dispose();
  }

  SessionEntry? get _selected {
    final id = widget.selectedId;
    if (id == null) return null;
    return widget.manager.byId(id);
  }

  /// 10 分钟内新建的会话数：连续创建会话时提示预算风险（Requirement 1.9）。
  bool get _budgetRisk {
    final cutoff = DateTime.now().subtract(const Duration(minutes: 10));
    final recent = widget.manager.sessions.where((e) => e.createdAt.isAfter(cutoff)).length;
    return recent >= 3;
  }

  void _select(String? id) {
    widget.onSelect(id);
    if (!_listFocus.hasFocus) _listFocus.requestFocus();
  }

  void _move(int delta) {
    final sessions = widget.manager.sessions;
    if (sessions.isEmpty) return;
    final cur = sessions.indexWhere((e) => e.id == widget.selectedId);
    final next = cur < 0 ? 0 : (cur + delta).clamp(0, sessions.length - 1);
    widget.onSelect(sessions[next].id);
  }

  KeyEventResult _onKey(FocusNode node, KeyEvent event) {
    if (event is! KeyDownEvent) return KeyEventResult.ignored;
    switch (event.logicalKey) {
      case LogicalKeyboardKey.arrowDown:
        _move(1);
        return KeyEventResult.handled;
      case LogicalKeyboardKey.arrowUp:
        _move(-1);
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
      builder: (context, _) => LayoutBuilder(
        builder: (context, box) {
          final list = _listPane();
          final detail = _detailPane();
          if (box.maxWidth < kSessionDetailBreakpoint) {
            return Column(
              children: [
                Expanded(flex: 4, child: list),
                Container(height: 1, color: C.line),
                Expanded(flex: 6, child: detail),
              ],
            );
          }
          return Row(
            children: [
              SizedBox(width: kSessionListWidth, child: list),
              Container(width: 1, color: C.line),
              Expanded(child: detail),
            ],
          );
        },
      ),
    );
  }

  // ── 清单 ────────────────────────────────────────────────────────────────

  Widget _listPane() {
    final sessions = widget.manager.sessions;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        _quotaBanner(),
        Expanded(
          child: sessions.isEmpty
              ? _empty()
              : Focus(
                  focusNode: _listFocus,
                  onKeyEvent: _onKey,
                  child: ListView.builder(
                    key: const Key('session-list'),
                    itemCount: sessions.length,
                    itemBuilder: (context, i) => _row(sessions[i]),
                  ),
                ),
        ),
      ],
    );
  }

  /// relay 每 IP 配额提示条（Requirement 1.9）。
  Widget _quotaBanner() {
    return Container(
      key: const Key('quota-banner'),
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
      decoration: const BoxDecoration(
        color: C.panel,
        border: Border(bottom: BorderSide(color: C.line)),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text('relay 每 IP 配额：hello 20 次 / 10 分钟 · 配对尝试 10 次 / 10 分钟',
              style: C.monoStyle(size: 11, color: C.dim)),
          if (_budgetRisk) ...[
            const SizedBox(height: 4),
            Text('10 分钟内已连续创建多条会话，配额预算可能吃满；先停掉不再使用的会话。',
                key: const Key('quota-risk'),
                style: C.sansStyle(size: 11.5, color: C.amber)),
          ],
        ],
      ),
    );
  }

  /// 空态：一句指引 + 「新建会话」，不画装饰插画。
  Widget _empty() {
    return Center(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          Text('还没有会话。', key: const Key('empty-title'), style: C.sansStyle(size: 14, w: FontWeight.w600)),
          const SizedBox(height: 6),
          Text('在「新建」里选一个身份，创建被控端或控制端会话。',
              style: C.sansStyle(size: 12.5, color: C.dim)),
          const SizedBox(height: 14),
          GestureDetector(
            key: const Key('new-session-button'),
            onTap: widget.onNew,
            child: Container(
              padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 9),
              decoration: BoxDecoration(
                color: C.cyanDk,
                border: Border.all(color: C.cyan),
                borderRadius: BorderRadius.circular(5),
              ),
              child: Text('新建会话', style: C.sansStyle(size: 12.5, color: C.cyan, w: FontWeight.w600)),
            ),
          ),
        ],
      ),
    );
  }

  Widget _row(SessionEntry e) {
    final selected = e.id == widget.selectedId;
    final accent = roleColor(e.role);
    return GestureDetector(
      key: Key('session-row-${e.id}'),
      behavior: HitTestBehavior.opaque,
      onTap: () => _select(e.id),
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
        decoration: BoxDecoration(
          color: selected ? C.panel2 : Colors.transparent,
          border: Border(
            left: BorderSide(color: selected ? accent : Colors.transparent, width: 2),
            bottom: const BorderSide(color: C.line),
          ),
        ),
        child: Row(
          crossAxisAlignment: CrossAxisAlignment.center,
          children: [
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Row(
                    children: [
                      RoleBadge(role: e.role),
                      const SizedBox(width: 6),
                      Flexible(
                        child: Text(displayName(e),
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: C.sansStyle(size: 14, w: FontWeight.w600)),
                      ),
                      const SizedBox(width: 8),
                      ModeBadge(entry: e),
                    ],
                  ),
                  const SizedBox(height: 4),
                  Row(
                    children: [
                      StatusTag(status: e.status),
                      const SizedBox(width: 10),
                      Flexible(
                        child: Text(sessionMeta(e),
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: C.monoStyle(size: 11.5, color: C.dim)),
                      ),
                    ],
                  ),
                  if (cooldownText(e) != null) ...[
                    const SizedBox(height: 4),
                    Text(cooldownText(e)!,
                        key: Key('row-cooldown-${e.id}'),
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: C.monoStyle(size: 11, color: C.amber)),
                  ],
                ],
              ),
            ),
            const SizedBox(width: 8),
            _primaryAction(e),
          ],
        ),
      ),
    );
  }

  /// 行内唯一的主操作：存活 = 停止 / 断开；未存活 = 启动。
  Widget _primaryAction(SessionEntry e) {
    final live = e.live;
    final label = live ? (e.isAgent ? '停止' : '断开') : '启动';
    return GestureDetector(
      key: Key('row-action-${e.id}'),
      onTap: () => live ? widget.manager.stop(e.id) : widget.manager.start(e.id),
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 5),
        decoration: BoxDecoration(
          color: live ? const Color(0xFF2A0F17) : C.panel,
          border: Border.all(color: live ? C.red : C.line2),
          borderRadius: BorderRadius.circular(5),
        ),
        child: Text(label, style: C.sansStyle(size: 11.5, color: live ? C.red : C.ink)),
      ),
    );
  }

  // ── 详情 ────────────────────────────────────────────────────────────────

  Widget _detailPane() {
    final e = _selected;
    return Focus(
      focusNode: _detailFocus,
      child: e == null
          ? Center(
              child: Text('在左侧选择一个会话，查看状态轨与通讯日志。',
                  key: const Key('detail-empty'), style: C.sansStyle(size: 12.5, color: C.dim)),
            )
          : Column(
              children: [
                _detailHeader(e),
                Expanded(child: _detailBody(e)),
              ],
            ),
    );
  }

  Widget _detailHeader(SessionEntry e) {
    final cooldown = cooldownText(e);
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
      decoration: const BoxDecoration(
        color: C.panel,
        border: Border(bottom: BorderSide(color: C.line)),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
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
              const Spacer(),
              if (e.live)
                _btn('重启', () => widget.manager.restart(e.id), key: const Key('detail-restart'))
              else
                _btn('启动', () => widget.manager.start(e.id), key: const Key('detail-start')),
              const SizedBox(width: 6),
              if (!e.isAgent && e.sid.isNotEmpty && !e.live) ...[
                _btn('按 sid 接管', () => widget.manager.attachBySid(e.sid, entryId: e.id),
                    key: const Key('detail-attach')),
                const SizedBox(width: 6),
              ],
              _btn('移除', () async {
                await widget.manager.remove(e.id);
                widget.onSelect(null);
              }, key: const Key('detail-remove'), danger: true),
            ],
          ),
          if (cooldown != null) ...[
            const SizedBox(height: 6),
            Text(cooldown,
                key: const Key('detail-cooldown'),
                style: C.monoStyle(size: 11.5, color: C.amber)),
          ],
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

  Widget _btn(String label, VoidCallback onTap, {Key? key, bool danger = false}) => GestureDetector(
        key: key,
        onTap: onTap,
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 5),
          decoration: BoxDecoration(
            color: danger ? const Color(0xFF2A0F17) : C.panel,
            border: Border.all(color: danger ? C.red : C.line2),
            borderRadius: BorderRadius.circular(5),
          ),
          child: Text(label, style: C.sansStyle(size: 11.5, color: danger ? C.red : C.ink)),
        ),
      );
}
