import 'package:material_ui/material_ui.dart';

import '../services/agent_binary.dart';
import '../state/controller_controller.dart';
import '../theme.dart';

class ControllerConfigView extends StatefulWidget {
  const ControllerConfigView({super.key, required this.controller, this.onSwitchRole});
  final ControllerController controller;
  final VoidCallback? onSwitchRole;

  @override
  State<ControllerConfigView> createState() => _ControllerConfigViewState();
}

class _ControllerConfigViewState extends State<ControllerConfigView> {
  late final TextEditingController _relay;
  late final TextEditingController _code;
  late final TextEditingController _name;

  @override
  void initState() {
    super.initState();
    final s = widget.controller.state;
    _relay = TextEditingController(text: s.relay);
    _code = TextEditingController(text: s.code);
    _name = TextEditingController(text: s.name);
  }

  @override
  void dispose() {
    _relay.dispose();
    _code.dispose();
    _name.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.controller;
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
                    child: Text('操控端 · protocol v3',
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
                onChanged: (v) => s.code = v.trim(),
                decoration: _dec('ABCD-1234'),
              ),
              const SizedBox(height: 4),
              Text('远端代理端窗口里显示的 8 位码，有效期由对方设定。',
                  style: C.sansStyle(size: 11.5, color: C.dim)),
              const SizedBox(height: 14),
              _label('RELAY'),
              TextField(
                key: const Key('controller-relay-input'),
                controller: _relay,
                style: C.monoStyle(size: 13),
                onChanged: (v) => s.relay = v.trim(),
                decoration: _dec('wss://… 或 tether1:<region>:<apiId>（留空则用本机配置）'),
              ),
              const SizedBox(height: 14),
              _label('会话别名（可选）'),
              TextField(
                key: const Key('controller-name-input'),
                controller: _name,
                style: C.monoStyle(size: 13),
                onChanged: (v) => s.name = v.trim(),
                decoration: _dec('留空则由远端主机名决定'),
              ),
              if (c.binaryError != null) ...[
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
                      Text(c.binaryError!, style: C.sansStyle(size: 12.5, color: C.red)),
                      const SizedBox(height: 6),
                      Text(cliBuildHint(), style: C.monoStyle(size: 11.5, color: C.ink)),
                    ],
                  ),
                ),
              ],
              const SizedBox(height: 18),
              GestureDetector(
                key: const Key('controller-start'),
                onTap: c.start,
                child: Container(
                  height: 44,
                  alignment: Alignment.center,
                  decoration: BoxDecoration(color: C.blue, borderRadius: BorderRadius.circular(6)),
                  child: Text('连接远端', style: C.sansStyle(size: 14, color: C.bg, w: FontWeight.w600)),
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
}
