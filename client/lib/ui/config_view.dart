import 'package:material_ui/material_ui.dart';

import '../state/agent_sessions.dart';
import '../theme.dart';

class ConfigView extends StatefulWidget {
  const ConfigView({super.key, required this.sessions, this.onSwitchRole});
  final AgentSessions sessions;
  final VoidCallback? onSwitchRole;

  @override
  State<ConfigView> createState() => _ConfigViewState();
}

class _ConfigViewState extends State<ConfigView> with SingleTickerProviderStateMixin {
  late final AnimationController _arc;
  late final TextEditingController _relay;
  late final TextEditingController _ttl;
  late final TextEditingController _idle;
  late final TextEditingController _name;
  late final TextEditingController _pairTtl;
  bool _advanced = false;

  @override
  void initState() {
    super.initState();
    final s = widget.sessions.normal.state;
    _arc = AnimationController(vsync: this, duration: const Duration(seconds: 6))..repeat();
    _relay = TextEditingController(text: s.relay);
    _ttl = TextEditingController(text: s.ttlText);
    _idle = TextEditingController(text: s.idleText);
    _name = TextEditingController(text: s.name);
    _pairTtl = TextEditingController(text: s.pairTtlText);
  }

  @override
  void dispose() {
    _arc.dispose();
    _relay.dispose();
    _ttl.dispose();
    _idle.dispose();
    _name.dispose();
    _pairTtl.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final sessions = widget.sessions;
    final c = sessions.normal;
    final s = c.state;
    return Center(
      child: SingleChildScrollView(
        padding: const EdgeInsets.symmetric(horizontal: 24, vertical: 16),
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 580),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                children: [
                  Image.asset('assets/tray/logo.png', width: 20, height: 20),
                  const SizedBox(width: 8),
                  Text('Tether Desktop', style: C.sansStyle(size: 18, w: FontWeight.w600)),
                  const SizedBox(width: 10),
                  Flexible(
                    child: Text('agent console · protocol v3',
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: C.monoStyle(size: 11.5, color: C.dim)),
                  ),
                ],
              ),
              const SizedBox(height: 10),
              SizedBox(
                height: 78,
                child: AnimatedBuilder(
                  animation: _arc,
                  builder: (_, _) => CustomPaint(painter: _ArcPainter(_arc.value)),
                ),
              ),
              _label('RELAY'),
              TextField(
                key: const Key('relay-input'),
                controller: _relay,
                style: C.monoStyle(size: 13),
                onChanged: (v) => s.relay = v.trim(),
                decoration: _dec('wss://… 或 tether1:<region>:<apiId>'),
              ),
              const SizedBox(height: 14),
              _label('MODE'),
              Row(
                children: [
                  Expanded(child: _seg('shell', s.mode == 'shell', '仅命令行', () => setState(() => s.mode = 'shell'))),
                  const SizedBox(width: 10),
                  Expanded(child: _seg('gui', s.mode == 'gui', '允许截屏/键鼠', () => setState(() => s.mode = 'gui'))),
                ],
              ),
              const SizedBox(height: 14),
              _label('POLICY'),
              Row(
                children: [
                  Expanded(child: _policy('readonly', '只读', '拒绝一切执行')),
                  const SizedBox(width: 8),
                  Expanded(child: _policy('confirm', '确认', '逐条在窗口内确认')),
                  const SizedBox(width: 8),
                  Expanded(child: _policy('auto', '自动', '直接执行全部命令')),
                ],
              ),
              const SizedBox(height: 14),
              _label('PRIVILEGE'),
              _privilege(sessions),
              const SizedBox(height: 12),
              GestureDetector(
                onTap: () => setState(() => _advanced = !_advanced),
                child: Row(
                  children: [
                    Text(_advanced ? '▾' : '▸', style: C.monoStyle(color: C.dim)),
                    const SizedBox(width: 6),
                    Text('高级选项', style: C.sansStyle(size: 12.5, color: C.dim)),
                  ],
                ),
              ),
              if (_advanced) ...[
                const SizedBox(height: 10),
                Row(
                  children: [
                    Expanded(child: _field('TTL', _ttl, (v) => s.ttlText = v.trim())),
                    const SizedBox(width: 10),
                    Expanded(child: _field('空闲超时', _idle, (v) => s.idleText = v.trim())),
                    const SizedBox(width: 10),
                    Expanded(
                      child: _field('配对码有效期', _pairTtl, (v) => s.pairTtlText = v.trim(),
                          key: const Key('pair-ttl-input')),
                    ),
                  ],
                ),
                const SizedBox(height: 10),
                _field('主机名', _name, (v) => s.name = v.trim()),
              ],
              if (c.binaryError != null) ...[
                const SizedBox(height: 12),
                Container(
                  key: const Key('binary-error'),
                  padding: const EdgeInsets.all(12),
                  decoration: BoxDecoration(
                    color: const Color(0xFF2A0F17),
                    border: Border.all(color: C.red),
                    borderRadius: BorderRadius.circular(6),
                  ),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(c.binaryError!, style: C.sansStyle(size: 12.5, color: C.red)),
                      const SizedBox(height: 6),
                      Text('go build -o client/assets/bin/windows/tether-agent.exe ./cmd/tether-agent',
                          style: C.monoStyle(size: 11.5, color: C.ink)),
                    ],
                  ),
                ),
              ],
              const SizedBox(height: 18),
              GestureDetector(
                key: const Key('start-button'),
                onTap: sessions.start,
                child: Container(
                  height: 44,
                  alignment: Alignment.center,
                  decoration: BoxDecoration(color: C.cyan, borderRadius: BorderRadius.circular(6)),
                  child: Text('启动会话', style: C.sansStyle(size: 14, color: C.bg, w: FontWeight.w600)),
                ),
              ),
              if (widget.onSwitchRole != null) ...[
                const SizedBox(height: 12),
                GestureDetector(
                  key: const Key('role-back'),
                  onTap: widget.onSwitchRole,
                  child: Text('← 切换角色', style: C.sansStyle(size: 12.5, color: C.dim)),
                ),
              ],
            ],
          ),
        ),
      ),
    );
  }

  Widget _label(String t) => Padding(
        padding: const EdgeInsets.only(bottom: 6),
        child: Text(t, style: C.monoStyle(size: 11, color: C.faint, w: FontWeight.w600)),
      );

  Widget _privilege(AgentSessions sessions) {
    final admin = sessions.normal.state.elevated;
    final wanted = sessions.elevatedWanted;
    final hint = !sessions.canElevate
        ? '代理端以本进程权限运行；agent 不会自行提权。'
        : admin
            ? '代理端已经以管理员/root 身份运行，不需要提权会话。'
            : wanted
                ? '启动时另起一个提权 agent（${sessions.elevatedName}），与普通会话并存。'
                    '它固定 auto 策略（危险命令黑名单仍拦截），无法在窗口内逐条确认；'
                    '系统会弹授权框，由你本人确认。'
                : '需要管理员/root 权限时打开右侧开关，另起一个提权会话。'
                    'agent 本身不会提权，也不会代输密码。';
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
      decoration: BoxDecoration(
        color: C.panel,
        border: Border.all(color: wanted ? C.amber : C.line2),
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
                  decoration: BoxDecoration(color: admin ? C.amber : C.dim, shape: BoxShape.circle)),
              const SizedBox(width: 8),
              Text(admin ? '管理员 / root' : '普通用户',
                  key: const Key('privilege-label'),
                  style: C.sansStyle(size: 13, w: FontWeight.w600)),
              const Spacer(),
              if (sessions.canElevate && !admin)
                _toggle(wanted, (v) => setState(() => sessions.setElevatedWanted(v))),
            ],
          ),
          const SizedBox(height: 6),
          Text(hint, style: C.sansStyle(size: 11.5, color: C.dim)),
          if (wanted && sessions.normal.state.policy == 'confirm') ...[
            const SizedBox(height: 4),
            Text('提权会话将以 auto 启动：confirm 需要 stdin 管道，提权子进程拿不到。',
                style: C.sansStyle(size: 11.5, color: C.amber)),
          ],
        ],
      ),
    );
  }

  Widget _toggle(bool on, ValueChanged<bool> onChanged) => GestureDetector(
        key: const Key('elevated-toggle'),
        onTap: () => onChanged(!on),
        child: Container(
          width: 40,
          height: 22,
          padding: const EdgeInsets.all(2),
          alignment: on ? Alignment.centerRight : Alignment.centerLeft,
          decoration: BoxDecoration(
            color: on ? C.cyanDk : C.panel2,
            border: Border.all(color: on ? C.cyan : C.line2),
            borderRadius: BorderRadius.circular(11),
          ),
          child: Container(
            width: 16,
            height: 16,
            decoration: BoxDecoration(color: on ? C.cyan : C.dim, shape: BoxShape.circle),
          ),
        ),
      );

  InputDecoration _dec(String hint) => InputDecoration(
        hintText: hint,
        hintStyle: C.monoStyle(size: 12.5, color: C.faint),
        filled: true,
        fillColor: C.panel,
        isDense: true,
        contentPadding: const EdgeInsets.symmetric(horizontal: 12, vertical: 12),
        enabledBorder: OutlineInputBorder(
          borderRadius: BorderRadius.circular(6),
          borderSide: const BorderSide(color: C.line2),
        ),
        focusedBorder: OutlineInputBorder(
          borderRadius: BorderRadius.circular(6),
          borderSide: const BorderSide(color: C.cyan),
        ),
      );

  Widget _seg(String value, bool on, String desc, VoidCallback tap) => GestureDetector(
        key: Key('mode-$value'),
        onTap: tap,
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
          decoration: BoxDecoration(
            color: on ? C.cyanDk : C.panel,
            border: Border.all(color: on ? C.cyan : C.line2),
            borderRadius: BorderRadius.circular(6),
          ),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(value, style: C.monoStyle(size: 13, color: on ? C.cyan : C.ink, w: FontWeight.w600)),
              const SizedBox(height: 2),
              Text(desc, style: C.sansStyle(size: 11.5, color: C.dim)),
            ],
          ),
        ),
      );

  Widget _policy(String value, String title, String desc) {
    final on = widget.sessions.normal.state.policy == value;
    return GestureDetector(
      key: Key('policy-$value'),
      onTap: () => setState(() => widget.sessions.normal.state.policy = value),
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 10),
        decoration: BoxDecoration(
          color: on ? C.cyanDk : C.panel,
          border: Border.all(color: on ? C.cyan : C.line2),
          borderRadius: BorderRadius.circular(6),
        ),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(title, style: C.sansStyle(size: 13, color: on ? C.cyan : C.ink, w: FontWeight.w600)),
            const SizedBox(height: 2),
            Text(desc, style: C.sansStyle(size: 11, color: C.dim)),
          ],
        ),
      ),
    );
  }

  Widget _field(String label, TextEditingController ctrl, ValueChanged<String> onChanged, {Key? key}) => Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          _label(label),
          TextField(
              key: key, controller: ctrl, style: C.monoStyle(size: 12.5), onChanged: onChanged, decoration: _dec('')),
        ],
      );
}

class _ArcPainter extends CustomPainter {
  _ArcPainter(this.t);
  final double t;

  @override
  void paint(Canvas canvas, Size size) {
    final y = size.height - 12;
    final path = Path()
      ..moveTo(18, y)
      ..quadraticBezierTo(size.width / 2, -size.height * 0.55, size.width - 18, y);
    canvas.drawPath(
      path,
      Paint()
        ..color = C.line2
        ..style = PaintingStyle.stroke
        ..strokeWidth = 1.4,
    );
    final metric = path.computeMetrics().first;
    final pos = metric.getTangentForOffset(metric.length * t);
    if (pos != null) {
      canvas.drawCircle(pos.position, 6, Paint()..color = C.cyan.withValues(alpha: 0.22));
      canvas.drawCircle(pos.position, 2.6, Paint()..color = C.cyan);
    }
    for (final x in [18.0, size.width - 18]) {
      canvas.drawCircle(Offset(x, y), 5, Paint()..color = C.cyanDk);
      canvas.drawCircle(
        Offset(x, y),
        5,
        Paint()
          ..color = C.cyan
          ..style = PaintingStyle.stroke
          ..strokeWidth = 1.2,
      );
    }
  }

  @override
  bool shouldRepaint(covariant _ArcPainter old) => old.t != t;
}
