import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../agent/models.dart';
import '../agent/relay.dart';
import '../state/session_manager.dart';
import '../theme.dart';
import 'config_view.dart';
import 'controller_config_view.dart';
import 'session_common.dart';
import 'toast.dart';

/// 会话创建页（Requirement 2）：未选身份时居中显示身份二选一，选中后移除
/// 身份选择区并展开该身份的表单。校验失败只走右下角提示小窗，**不 spawn 进程、不发起 connect**；
/// 创建成功后由调用方跳转会话管理页并选中新会话，本页立即启动 / 连接该会话。
class SessionCreateView extends StatefulWidget {
  const SessionCreateView({
    super.key,
    required this.manager,
    required this.onCreated,
    this.initialRole,
    this.onRoleChanged,
  });

  final SessionManager manager;

  /// 创建成功；调用方负责跳页并选中新会话，本页随后自动启动 / 连接。
  final void Function(SessionEntry) onCreated;

  /// 预选身份；null = 不预选（Requirement 4.3）。
  final ClientRole? initialRole;

  /// 表单内身份变化时同步外层（草稿 tab 的身份色跟踪）。
  final ValueChanged<ClientRole?>? onRoleChanged;

  @override
  State<SessionCreateView> createState() => _SessionCreateViewState();
}

class _SessionCreateViewState extends State<SessionCreateView> {
  /// 默认不预选（Requirement 2.1），除非调用方指定 [SessionCreateView.initialRole]。
  ClientRole? _role;

  @override
  void initState() {
    super.initState();
    _role = widget.initialRole;
  }

  /// 右下角提示小窗的错误源（3 秒自动消失，可提前关闭）。
  final ValueNotifier<String?> _error = ValueNotifier<String?>(null);

  @override
  void dispose() {
    _error.dispose();
    super.dispose();
  }

  void _fail(String message) => _error.value = message;

  void _setRole(ClientRole? role) {
    setState(() => _role = role);
    widget.onRoleChanged?.call(role);
  }

  void _createAgent(AgentFormValues v) {
    final err = SessionManager.validateAgent(
      relay: v.relay,
      mode: v.mode,
      privilege: v.privilege,
      long: v.long,
      ttlText: v.ttlText,
      idleText: v.idleText,
      pairTtlText: v.pairTtlText,
    );
    if (err != null) {
      _fail(err);
      return;
    }
    try {
      final entry = widget.manager.createAgent(
        name: v.name,
        relay: v.relay,
        mode: v.mode,
        privilege: v.privilege,
        long: v.long,
        ttlText: v.ttlText,
        idleText: v.idleText,
        pairTtlText: v.pairTtlText,
      );
      widget.onCreated(entry);
      unawaited(widget.manager.start(entry.id));
    } on ArgumentError catch (e) {
      _fail('${e.message}');
    }
  }

  void _createController(ControllerFormValues v) {
    final err = SessionManager.validateController(
      code: v.code,
      relay: v.relay,
      connectTimeoutText: v.connectTimeoutText,
    );
    if (err != null) {
      _fail(err);
      return;
    }
    try {
      final entry = widget.manager.createController(
        name: v.name,
        code: v.code,
        relay: v.relay,
        connectTimeoutText: v.connectTimeoutText,
      );
      widget.onCreated(entry);
      unawaited(widget.manager.start(entry.id));
    } on ArgumentError catch (e) {
      _fail('${e.message}');
    }
  }

  /// 创建页默认沿用上一次使用的参数（Requirement 6.4）；
  /// 没有历史（或历史 relay 为空）时回落到编译期 TETHER_RELAY 预置值。
  AgentFormValues _agentInitial() {
    final last = widget.manager.lastAgent;
    if (last == null) return const AgentFormValues(relay: relayDefine);
    return AgentFormValues(
      relay: last.relay.isEmpty ? relayDefine : last.relay,
      mode: last.mode.isEmpty ? 'shell' : last.mode,
      privilege: last.privilege.isEmpty ? 'user' : last.privilege,
      long: last.long,
      name: last.name,
      ttlText: last.ttlText.isEmpty ? '2h' : last.ttlText,
      idleText: last.idleText.isEmpty ? '15m' : last.idleText,
      pairTtlText: last.pairTtlText.isEmpty ? '5m' : last.pairTtlText,
    );
  }

  ControllerFormValues _controllerInitial() {
    final last = widget.manager.lastController;
    if (last == null) return const ControllerFormValues(relay: relayDefine);
    return ControllerFormValues(
      code: '',
      relay: last.relay.isEmpty ? relayDefine : last.relay,
      name: last.name,
      connectTimeoutText: last.connectTimeoutText.isEmpty ? '90s' : last.connectTimeoutText,
    );
  }

  @override
  Widget build(BuildContext context) {
    return Stack(
      children: [
        Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            if (_role == null)
              Expanded(child: Center(child: _roleChoice()))
            else
              Expanded(child: _form()),
          ],
        ),
        Positioned(
          right: 16,
          bottom: 16,
          child: ErrorToast(
            source: _error,
            error: () => _error.value,
            clear: () => _error.value = null,
          ),
        ),
      ],
    );
  }

  Widget _roleChoice() {
    return Padding(
      key: const Key('role-choice'),
      padding: const EdgeInsets.fromLTRB(24, 16, 24, 12),
      child: Center(
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 620),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                children: [
                  Image.asset('assets/tray/logo.png', width: 20, height: 20),
                  const SizedBox(width: 8),
                  Text('Tether Desktop', style: C.sansStyle(size: 18, w: FontWeight.w600)),
                  const SizedBox(width: 10),
                  Flexible(
                    child: Text('新建会话 · 先选身份',
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                        style: C.monoStyle(size: 11.5, color: C.dim)),
                  ),
                ],
              ),
              const SizedBox(height: 12),
              IntrinsicHeight(
                child: Row(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [
                    Expanded(
                      child: _card(ClientRole.agent, '被控端', '本机被远端操控',
                          '生成配对码，等对方连进来；命令确认也在这里'),
                    ),
                    const SizedBox(width: 12),
                    Expanded(
                      child: _card(ClientRole.controller, '控制端', '我要连到一台远端主机',
                          '输入配对码建立会话；看对端日志，复制 skill 文本'),
                    ),
                  ],
                ),
              ),
              if (_role == null) ...[
                const SizedBox(height: 20),
                Text('先在上方选择一个身份，再填写该身份的会话参数。',
                  key: const Key('role-hint'),
                  textAlign: TextAlign.center,
                    style: C.sansStyle(size: 12.5, color: C.dim)),
              ],
            ],
          ),
        ),
      ),
    );
  }

  Widget _form() {
    if (_role == ClientRole.agent) {
      return AgentForm(
        key: const Key('agent-form'),
        initial: _agentInitial(),
        onSubmit: _createAgent,
        onBack: () => _setRole(null),
      );
    }
    return ControllerForm(
      key: const Key('controller-form'),
      initial: _controllerInitial(),
      onSubmit: _createController,
      onBack: () => _setRole(null),
    );
  }

  Widget _card(ClientRole role, String title, String sub, String detail) {
    final on = _role == role;
    final accent = roleColor(role);
    return GestureDetector(
      key: Key('role-${role.name}'),
      behavior: HitTestBehavior.opaque,
      onTap: () => _setRole(role),
      child: Container(
        padding: const EdgeInsets.all(14),
        decoration: BoxDecoration(
          color: on ? C.panel2 : C.panel,
          border: Border.all(color: on ? accent : C.line2, width: on ? 1.4 : 1),
          borderRadius: BorderRadius.circular(6),
        ),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                Container(
                  width: 8,
                  height: 8,
                  decoration: BoxDecoration(
                    color: on ? accent : C.faint,
                    shape: BoxShape.circle,
                  ),
                ),
                const SizedBox(width: 8),
                Text(title, style: C.sansStyle(size: 15, color: on ? accent : C.ink, w: FontWeight.w600)),
              ],
            ),
            const SizedBox(height: 6),
            Text(sub, style: C.sansStyle(size: 12.5, color: C.ink)),
            const SizedBox(height: 4),
            Text(detail, style: C.sansStyle(size: 11.5, color: C.dim)),
          ],
        ),
      ),
    );
  }
}
