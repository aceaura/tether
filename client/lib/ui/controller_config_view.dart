import 'package:material_ui/material_ui.dart';

import '../services/agent_binary.dart';
import '../state/controller_controller.dart';
import '../theme.dart';

/// 控制端表单的取值（会话创建页与单会话配置页共用）。
class ControllerFormValues {
  const ControllerFormValues({
    this.code = '',
    this.relay = '',
    this.name = '',
    this.long = false,
    this.connectTimeoutText = '90s',
  });

  final String code;
  final String relay;
  final String name;

  /// 会话模式：true = 长期，false = 临时。
  final bool long;
  final String connectTimeoutText;
}

/// 控制端会话表单（Requirement 2.3 / 2.7 / 3.1）。
///
/// 顺序：配对码 → RELAY → 会话别名 → 会话模式（紧跟会话别名下方，不进高级选项）
/// → 高级选项（两种模式都默认折叠；临时 = 连接超时，长期 = 连接超时 + 说明行）。
///
/// 保留的 widget key：`controller-code-input` / `controller-relay-input` /
/// `controller-name-input` / `controller-start` / `controller-binary-error` /
/// `role-back`。
class ControllerForm extends StatefulWidget {
  const ControllerForm({
    super.key,
    this.initial = const ControllerFormValues(),
    required this.onSubmit,
    this.onChanged,
    this.onBack,
    this.binaryError,
    this.submitLabel = '创建会话',
  });

  /// 只在首次构建时读取。
  final ControllerFormValues initial;
  final void Function(ControllerFormValues) onSubmit;
  final void Function(ControllerFormValues)? onChanged;
  final VoidCallback? onBack;
  final String? binaryError;
  final String submitLabel;

  @override
  State<ControllerForm> createState() => _ControllerFormState();
}

class _ControllerFormState extends State<ControllerForm> {
  late final TextEditingController _relay;
  late final TextEditingController _code;
  late final TextEditingController _name;
  late final TextEditingController _timeout;
  late bool _long;

  /// 高级选项：临时与长期**都默认折叠**（Requirement 2.7）。
  bool _advanced = false;

  @override
  void initState() {
    super.initState();
    final v = widget.initial;
    _relay = TextEditingController(text: v.relay);
    _code = TextEditingController(text: v.code);
    _name = TextEditingController(text: v.name);
    _timeout = TextEditingController(text: v.connectTimeoutText);
    _long = v.long;
  }

  @override
  void dispose() {
    _relay.dispose();
    _code.dispose();
    _name.dispose();
    _timeout.dispose();
    super.dispose();
  }

  ControllerFormValues get _values => ControllerFormValues(
        code: _code.text.trim(),
        relay: _relay.text.trim(),
        name: _name.text.trim(),
        long: _long,
        connectTimeoutText: _timeout.text.trim(),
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
                    child: Text('控制端 · protocol v3',
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: C.monoStyle(size: 11.5, color: C.dim)),
                  ),
                ],
              ),
              const SizedBox(height: 16),
              _label('配对码'),
              TextField(
                key: const Key('controller-code-input'),
                controller: _code,
                autofocus: true,
                textCapitalization: TextCapitalization.characters,
                style: C.monoStyle(size: 20, color: C.blue, w: FontWeight.w600),
                onChanged: (_) => _emit(),
                decoration: _dec('ABCD-1234'),
              ),
              const SizedBox(height: 4),
              Text('远端被控端窗口里显示的 8 位码，有效期由对方设定。',
                  style: C.sansStyle(size: 11.5, color: C.dim)),
              const SizedBox(height: 14),
              _label('RELAY'),
              TextField(
                key: const Key('controller-relay-input'),
                controller: _relay,
                style: C.monoStyle(size: 13),
                onChanged: (_) => _emit(),
                decoration: _dec('wss://… 或 tether1:<region>:<apiId>（留空则用本机配置）'),
              ),
              const SizedBox(height: 14),
              _label('会话别名（可选）'),
              TextField(
                key: const Key('controller-name-input'),
                controller: _name,
                style: C.monoStyle(size: 13),
                onChanged: (_) => _emit(),
                decoration: _dec('留空则由远端主机名决定'),
              ),
              const SizedBox(height: 14),
              // 会话模式紧跟会话别名下方，是表单主区的一行（Requirement 3.1）。
              _label('会话模式'),
              Row(
                children: [
                  Expanded(
                      child: _seg('controller-session-mode-temporary', '临时', !_long,
                          '时长由远端被控端决定', () => setState(() => _long = false))),
                  const SizedBox(width: 10),
                  Expanded(
                      child: _seg('controller-session-mode-long', '长期', _long,
                          '断线自动重连，直到一方主动断开', () => setState(() => _long = true))),
                ],
              ),
              const SizedBox(height: 12),
              GestureDetector(
                key: const Key('controller-advanced-toggle'),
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
                  key: const Key('controller-binary-error'),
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
                      Text(cliBuildHint(), style: C.monoStyle(size: 11.5, color: C.ink)),
                    ],
                  ),
                ),
              ],
              const SizedBox(height: 18),
              GestureDetector(
                key: const Key('controller-start'),
                behavior: HitTestBehavior.opaque,
                onTap: () => widget.onSubmit(_values),
                child: Container(
                  height: 44,
                  alignment: Alignment.center,
                  decoration: BoxDecoration(color: C.blue, borderRadius: BorderRadius.circular(6)),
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

  /// 高级选项内容随会话模式切换（Requirement 2.7）：临时 = 连接超时；
  /// 长期 = 连接超时 + 一行说明。
  List<Widget> _advancedBody() {
    if (!_advanced) return const [];
    return [
      const SizedBox(height: 10),
      Row(
        children: [
          Expanded(
            child: _field('连接超时', _timeout, (v) => _emit(),
                key: const Key('controller-connect-timeout-input')),
          ),
        ],
      ),
      if (_long) ...[
        const SizedBox(height: 8),
        Text('长期会话不设时长上限，断线自动重连直到一方主动断开',
            key: const Key('controller-long-mode-note'),
            style: C.sansStyle(size: 11.5, color: C.dim)),
      ],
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
          borderSide: const BorderSide(color: C.blue),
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
            color: on ? C.panel2 : C.panel,
            border: Border.all(color: on ? C.blue : C.line2, width: on ? 1.4 : 1),
            borderRadius: BorderRadius.circular(6),
          ),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(title, style: C.monoStyle(size: 13, color: on ? C.blue : C.ink, w: FontWeight.w600)),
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

/// 单会话控制端配置页（单角色嵌入用）：表单抽到 [ControllerForm]。
class ControllerConfigView extends StatefulWidget {
  const ControllerConfigView({super.key, required this.controller, this.onSwitchRole});

  final ControllerController controller;
  final VoidCallback? onSwitchRole;

  @override
  State<ControllerConfigView> createState() => _ControllerConfigViewState();
}

class _ControllerConfigViewState extends State<ControllerConfigView> {
  ControllerFormValues _valuesOf(ControllerController c) {
    final s = c.state;
    return ControllerFormValues(
      code: s.code,
      relay: s.relay,
      name: s.name,
      long: c.long,
      connectTimeoutText: c.connectTimeoutText,
    );
  }

  void _apply(ControllerFormValues v) {
    final c = widget.controller;
    final s = c.state;
    s.code = v.code;
    s.relay = v.relay;
    s.name = v.name;
    c.long = v.long;
    c.connectTimeoutText = v.connectTimeoutText;
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.controller;
    return ListenableBuilder(
      listenable: c,
      builder: (context, _) => ControllerForm(
        initial: _valuesOf(c),
        binaryError: c.binaryError,
        submitLabel: '连接远端',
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
