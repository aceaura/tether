import 'package:material_ui/material_ui.dart';

import '../agent/models.dart';
import '../theme.dart';

Color roleColor(ClientRole r) => r == ClientRole.agent ? C.cyan : C.blue;

/// Startup role picker: the link arc's two ends are the two roles, and the
/// travelling dot runs toward whichever end is selected.
class RoleView extends StatefulWidget {
  const RoleView({super.key, required this.onPick});
  final void Function(ClientRole) onPick;

  @override
  State<RoleView> createState() => _RoleViewState();
}

class _RoleViewState extends State<RoleView> with SingleTickerProviderStateMixin {
  late final AnimationController _arc;
  ClientRole _role = ClientRole.agent;

  @override
  void initState() {
    super.initState();
    _arc = AnimationController(vsync: this, duration: const Duration(seconds: 5))..repeat();
  }

  @override
  void dispose() {
    _arc.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final accent = roleColor(_role);
    return Center(
      child: SingleChildScrollView(
        padding: const EdgeInsets.symmetric(horizontal: 24, vertical: 16),
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 620),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                children: [
                  Image.asset('assets/tray/logo.png', width: 22, height: 22),
                  const SizedBox(width: 8),
                  Text('Tether Desktop', style: C.sansStyle(size: 18, w: FontWeight.w600)),
                  const SizedBox(width: 10),
                  Flexible(
                    child: Text('选择角色 · 一次只跑一个',
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: C.monoStyle(size: 11.5, color: C.dim)),
                  ),
                ],
              ),
              const SizedBox(height: 6),
              SizedBox(
                height: 96,
                child: AnimatedBuilder(
                  animation: _arc,
                  builder: (_, _) => CustomPaint(painter: _RoleArcPainter(t: _arc.value, role: _role)),
                ),
              ),
              IntrinsicHeight(
                child: Row(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [
                    Expanded(
                      child: _card(
                        ClientRole.agent,
                        '代理端',
                        '我是被控的那台主机',
                        '生成配对码，等对方连进来；命令确认也在这里',
                      ),
                    ),
                    const SizedBox(width: 12),
                    Expanded(
                      child: _card(
                        ClientRole.controller,
                        '操控端',
                        '我要连到一台远端主机',
                        '输入配对码建立会话；看对端日志，复制 skill 文本',
                      ),
                    ),
                  ],
                ),
              ),
              const SizedBox(height: 18),
              GestureDetector(
                key: const Key('role-continue'),
                onTap: () => widget.onPick(_role),
                child: Container(
                  height: 44,
                  alignment: Alignment.center,
                  decoration: BoxDecoration(color: accent, borderRadius: BorderRadius.circular(6)),
                  child: Text(
                    _role == ClientRole.agent ? '以代理端继续' : '以操控端继续',
                    style: C.sansStyle(size: 14, color: C.bg, w: FontWeight.w600),
                  ),
                ),
              ),
              const SizedBox(height: 10),
              Text('角色可以随时在配置页切换。', style: C.sansStyle(size: 12, color: C.faint)),
            ],
          ),
        ),
      ),
    );
  }

  Widget _card(ClientRole role, String title, String sub, String detail) {
    final on = _role == role;
    final accent = roleColor(role);
    return GestureDetector(
      key: Key('role-${role.name}'),
      onTap: () => setState(() => _role = role),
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

class _RoleArcPainter extends CustomPainter {
  _RoleArcPainter({required this.t, required this.role});
  final double t;
  final ClientRole role;

  @override
  void paint(Canvas canvas, Size size) {
    final accent = roleColor(role);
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
    final half = metric.length / 2;
    final lit = role == ClientRole.agent
        ? metric.extractPath(0, half)
        : metric.extractPath(half, metric.length);
    canvas.drawPath(
      lit,
      Paint()
        ..color = accent.withValues(alpha: 0.6)
        ..style = PaintingStyle.stroke
        ..strokeWidth = 1.8,
    );

    final frac = role == ClientRole.agent ? 1 - t : t;
    final pos = metric.getTangentForOffset(metric.length * frac);
    if (pos != null) {
      canvas.drawCircle(pos.position, 6, Paint()..color = accent.withValues(alpha: 0.22));
      canvas.drawCircle(pos.position, 2.6, Paint()..color = accent);
    }

    _end(canvas, Offset(18, y), role == ClientRole.agent, accent);
    _end(canvas, Offset(size.width - 18, y), role == ClientRole.controller, accent);
  }

  void _end(Canvas canvas, Offset at, bool on, Color accent) {
    if (on) {
      canvas.drawCircle(at, 9, Paint()..color = accent.withValues(alpha: 0.18));
      canvas.drawCircle(at, 5, Paint()..color = accent);
      return;
    }
    canvas.drawCircle(at, 5, Paint()..color = C.panel);
    canvas.drawCircle(
      at,
      5,
      Paint()
        ..color = C.line2
        ..style = PaintingStyle.stroke
        ..strokeWidth = 1.2,
    );
  }

  @override
  bool shouldRepaint(covariant _RoleArcPainter old) => old.t != t || old.role != role;
}
