import 'package:material_ui/material_ui.dart';

import '../state/agent_controller.dart';
import '../theme.dart';

/// 被控端表单的取值（会话创建页与单会话配置页共用）。
class AgentFormValues {
  const AgentFormValues({
    this.relay = '',
    this.mode = 'shell',
    this.privilege = 'user',
    this.long = false,
    this.name = '',
    this.ttlText = '2h',
    this.idleText = '15m',
    this.pairTtlText = '5m',
  });

  final String relay;
  final String mode;
  final String privilege;

  /// 会话模式：true = 长期，false = 临时。
  final bool long;
  final String name;
  final String ttlText;
  final String idleText;
  final String pairTtlText;
}

/// 被控端会话表单（Requirement 2.2 / 2.7 / 3.1 / 3.2）。
///
/// 顺序：RELAY → MODE → PRIVILEGE → 会话模式（表单主区，不进高级选项）→
/// 会话名 → 高级选项（两种模式都默认折叠，内容随模式切换）。
///
/// 保留的 widget key：`relay-input` / `mode-shell` / `mode-gui` /
/// `privilege-user` / `privilege-admin` / `pair-ttl-input` / `start-button` /
/// `role-back` / `binary-error`。
class AgentForm extends StatefulWidget {
  const AgentForm({
    super.key,
    this.initial = const AgentFormValues(),
    required this.onSubmit,
    this.onChanged,
    this.onBack,
    this.binaryError,
    this.submitLabel = '创建会话',
    this.leading,
  });

  /// 只在首次构建时读取（表单随后由自身状态驱动）。
  final AgentFormValues initial;
  final void Function(AgentFormValues) onSubmit;
  final void Function(AgentFormValues)? onChanged;
  final VoidCallback? onBack;
  final String? binaryError;
  final String submitLabel;

  /// 标题行下方的附加内容（单会话配置页的链路弧线）。
  final Widget? leading;

  @override
  State<AgentForm> createState() => _AgentFormState();
}

class _AgentFormState extends State<AgentForm> {
  late final TextEditingController _relay;
  late final TextEditingController _ttl;
  late final TextEditingController _idle;
  late final TextEditingController _name;
  late final TextEditingController _pairTtl;
  late String _mode;
  late String _privilege;
  late bool _long;

  /// 高级选项：临时与长期**都默认折叠**（Requirement 2.7）。
  bool _advanced = false;

  @override
  void initState() {
    super.initState();
    final v = widget.initial;
    _relay = TextEditingController(text: v.relay);
    _ttl = TextEditingController(text: v.ttlText);
    _idle = TextEditingController(text: v.idleText);
    _name = TextEditingController(text: v.name);
    _pairTtl = TextEditingController(text: v.pairTtlText);
    _mode = v.mode;
    _privilege = v.privilege;
    _long = v.long;
  }

  @override
  void dispose() {
    _relay.dispose();
    _ttl.dispose();
    _idle.dispose();
    _name.dispose();
    _pairTtl.dispose();
    super.dispose();
  }

  AgentFormValues get _values => AgentFormValues(
        relay: _relay.text.trim(),
        mode: _mode,
        privilege: _privilege,
        long: _long,
        name: _name.text.trim(),
        ttlText: _ttl.text.trim(),
        idleText: _idle.text.trim(),
        pairTtlText: _pairTtl.text.trim(),
      );

  void _emit() => widget.onChanged?.call(_values);

  @override
  Widget build(BuildContext context) {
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
                    child: Text('被控端 · protocol v3',
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: C.monoStyle(size: 11.5, color: C.dim)),
                  ),
                ],
              ),
              if (widget.leading != null) ...[
                const SizedBox(height: 10),
                widget.leading!,
              ],
              const SizedBox(height: 10),
              _label('RELAY'),
              TextField(
                key: const Key('relay-input'),
                controller: _relay,
                style: C.monoStyle(size: 13),
                onChanged: (_) => _emit(),
                decoration: _dec('wss://… 或 tether1:<region>:<apiId>'),
              ),
              const SizedBox(height: 14),
              _label('MODE'),
              Row(
                children: [
                  Expanded(
                      child: _seg('mode-shell', 'shell', _mode == 'shell', '仅命令行',
                          () => setState(() => _mode = 'shell'))),
                  const SizedBox(width: 10),
                  Expanded(
                      child: _seg('mode-gui', 'gui', _mode == 'gui', '允许截屏/键鼠',
                          () => setState(() => _mode = 'gui'))),
                ],
              ),
              const SizedBox(height: 14),
              _label('PRIVILEGE'),
              Row(
                children: [
                  Expanded(
                      child: _seg('privilege-user', '当前用户', _privilege == 'user', '以当前用户权限运行',
                          () => setState(() => _privilege = 'user'))),
                  const SizedBox(width: 10),
                  Expanded(
                      child: _seg('privilege-admin', '管理员', _privilege == 'admin', '以管理员权限运行，需系统授权',
                          () => setState(() => _privilege = 'admin'))),
                ],
              ),
              const SizedBox(height: 14),
              // 会话模式紧跟 PRIVILEGE 下方，是表单主区的一行（Requirement 3.1）。
              _label('会话模式'),
              Row(
                children: [
                  Expanded(
                      child: _seg('session-mode-temporary', '临时', !_long, '按 TTL 与空闲超时自动结束',
                          () => setState(() => _long = false))),
                  const SizedBox(width: 10),
                  Expanded(
                      child: _seg('session-mode-long', '长期', _long, '一直保持，断线自动重连',
                          () => setState(() => _long = true))),
                ],
              ),
              const SizedBox(height: 14),
              _label('会话名（可选）'),
              TextField(
                key: const Key('agent-name-input'),
                controller: _name,
                style: C.monoStyle(size: 13),
                onChanged: (_) => _emit(),
                decoration: _dec('留空则用本机主机名'),
              ),
              const SizedBox(height: 12),
              GestureDetector(
                key: const Key('advanced-toggle'),
                behavior: HitTestBehavior.opaque,
                onTap: () => setState(() => _advanced = !_advanced),
                child: Row(
                  children: [
                    Text(_advanced ? '▾' : '▸', style: C.monoStyle(color: C.dim)),
                    const SizedBox(width: 6),
                    Text('高级选项', style: C.sansStyle(size: 12.5, color: C.dim)),
                  ],
                ),
              ),
              ..._advancedBody(),
              if (widget.binaryError != null) ...[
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
                      Text(widget.binaryError!, style: C.sansStyle(size: 12.5, color: C.red)),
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
                behavior: HitTestBehavior.opaque,
                onTap: () => widget.onSubmit(_values),
                child: Container(
                  height: 44,
                  alignment: Alignment.center,
                  decoration: BoxDecoration(color: C.cyan, borderRadius: BorderRadius.circular(6)),
                  child: Text(widget.submitLabel,
                      style: C.sansStyle(size: 14, color: C.bg, w: FontWeight.w600)),
                ),
              ),
              if (widget.onBack != null) ...[
                const SizedBox(height: 12),
                GestureDetector(
                  key: const Key('role-back'),
                  behavior: HitTestBehavior.opaque,
                  onTap: widget.onBack,
                  child: Text('← 重新选择身份', style: C.sansStyle(size: 12.5, color: C.dim)),
                ),
              ],
            ],
          ),
        ),
      ),
    );
  }

  /// 高级选项内容随会话模式切换（Requirement 2.7）：
  /// 临时 = TTL / 空闲超时 / 配对码有效期；长期 = 配对码有效期 + 一行说明，
  /// **不显示** TTL / 空闲输入框（不是置灰）。
  List<Widget> _advancedBody() {
    if (!_advanced) return const [];
    if (_long) {
      return [
        const SizedBox(height: 10),
        Row(
          children: [
            Expanded(
              child: _field('配对码有效期', _pairTtl, (v) => _emit(),
                  key: const Key('pair-ttl-input')),
            ),
          ],
        ),
        const SizedBox(height: 8),
        Text('长期会话不设 TTL / 空闲超时',
            key: const Key('long-mode-note'),
            style: C.sansStyle(size: 11.5, color: C.dim)),
      ];
    }
    return [
      const SizedBox(height: 10),
      Row(
        children: [
          Expanded(child: _field('TTL', _ttl, (v) => _emit(), key: const Key('ttl-input'))),
          const SizedBox(width: 10),
          Expanded(child: _field('空闲超时', _idle, (v) => _emit(), key: const Key('idle-input'))),
          const SizedBox(width: 10),
          Expanded(
            child: _field('配对码有效期', _pairTtl, (v) => _emit(),
                key: const Key('pair-ttl-input')),
          ),
        ],
      ),
    ];
  }

  Widget _label(String t) => Padding(
        padding: const EdgeInsets.only(bottom: 6),
        child: Text(t, style: C.monoStyle(size: 11, color: C.faint, w: FontWeight.w600)),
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

  Widget _seg(String key, String title, bool on, String desc, VoidCallback tap) => GestureDetector(
        key: Key(key),
        behavior: HitTestBehavior.opaque,
        onTap: () {
          tap();
          _emit();
        },
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
          decoration: BoxDecoration(
            color: on ? C.cyanBg : C.panel,
            border: Border.all(color: on ? C.cyan : C.line2),
            borderRadius: BorderRadius.circular(6),
          ),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(title, style: C.monoStyle(size: 13, color: on ? C.cyan : C.ink, w: FontWeight.w600)),
              const SizedBox(height: 2),
              Text(desc, style: C.sansStyle(size: 11.5, color: C.dim)),
            ],
          ),
        ),
      );

  Widget _field(String label, TextEditingController ctrl, ValueChanged<String> onChanged, {Key? key}) =>
      Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          _label(label),
          TextField(
              key: key, controller: ctrl, style: C.monoStyle(size: 12.5), onChanged: onChanged, decoration: _dec('')),
        ],
      );
}

/// 单会话被控端配置页（单角色嵌入 / 冒烟测试用）：表单抽到 [AgentForm]。
class ConfigView extends StatefulWidget {
  const ConfigView({super.key, required this.controller, this.onSwitchRole});

  final AgentController controller;
  final VoidCallback? onSwitchRole;

  @override
  State<ConfigView> createState() => _ConfigViewState();
}

class _ConfigViewState extends State<ConfigView> with SingleTickerProviderStateMixin {
  late final AnimationController _arc;

  @override
  void initState() {
    super.initState();
    _arc = AnimationController(vsync: this, duration: const Duration(seconds: 6))..repeat();
  }

  @override
  void dispose() {
    _arc.dispose();
    super.dispose();
  }

  AgentFormValues _valuesOf(AgentController c) {
    final s = c.state;
    return AgentFormValues(
      relay: s.relay,
      mode: s.mode,
      privilege: s.privilege,
      long: c.long,
      name: s.name,
      ttlText: s.ttlText,
      idleText: s.idleText,
      pairTtlText: s.pairTtlText,
    );
  }

  void _apply(AgentFormValues v) {
    final c = widget.controller;
    final s = c.state;
    s.relay = v.relay;
    s.mode = v.mode;
    s.privilege = v.privilege;
    s.name = v.name;
    s.ttlText = v.ttlText;
    s.idleText = v.idleText;
    s.pairTtlText = v.pairTtlText;
    c.long = v.long;
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.controller;
    return ListenableBuilder(
      listenable: c,
      builder: (context, _) => AgentForm(
        initial: _valuesOf(c),
        leading: SizedBox(
          height: 78,
          child: AnimatedBuilder(
            animation: _arc,
            builder: (_, _) => CustomPaint(painter: _ArcPainter(_arc.value)),
          ),
        ),
        binaryError: c.binaryError,
        submitLabel: '启动会话',
        onBack: widget.onSwitchRole,
        onChanged: _apply,
        onSubmit: (v) {
          _apply(v);
          c.start();
        },
      ),
    );
  }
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
      canvas.drawCircle(Offset(x, y), 5, Paint()..color = C.cyanBg);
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
