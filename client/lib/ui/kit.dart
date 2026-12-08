import 'package:material_ui/material_ui.dart';

import '../theme.dart';

/// 状态卡：标题行（等宽 11 / 字距 .6 / 下边框）+ 内容区（左右 12）。无投影。
class KCard extends StatelessWidget {
  const KCard({
    super.key,
    required this.title,
    required this.children,
    this.titleColor,
  });

  final String title;
  final List<Widget> children;
  final Color? titleColor;

  @override
  Widget build(BuildContext context) => Container(
    margin: const EdgeInsets.fromLTRB(10, 9, 10, 0),
    clipBehavior: Clip.antiAlias,
    decoration: BoxDecoration(
      color: C.panel,
      border: Border.all(color: C.line2),
      borderRadius: BorderRadius.circular(8),
    ),
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Container(
          padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 5),
          decoration: const BoxDecoration(
            border: Border(bottom: BorderSide(color: C.line2)),
          ),
          child: Text(
            title,
            style: C
                .monoStyle(
                  size: 11,
                  color: titleColor ?? C.ink,
                  w: FontWeight.w600,
                )
                .copyWith(letterSpacing: 0.6),
          ),
        ),
        Padding(
          padding: const EdgeInsets.fromLTRB(12, 6, 12, 4),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: children,
          ),
        ),
      ],
    ),
  );
}

/// 两列键值：键列 62px 偏暗；[cut] 单行省略号 + tooltip 暴露完整值。
class Kv extends StatelessWidget {
  const Kv(
    this.k,
    this.v, {
    super.key,
    this.cut = false,
    this.valueColor,
    this.tooltip,
  });

  final String k;
  final String v;
  final bool cut;
  final Color? valueColor;
  final String? tooltip;

  @override
  Widget build(BuildContext context) {
    Widget value = Text(
      v,
      maxLines: cut ? 1 : null,
      overflow: cut ? TextOverflow.ellipsis : null,
      style: C.monoStyle(size: 11.5, color: valueColor ?? C.dim),
    );
    if (cut) value = Tooltip(message: tooltip ?? v, child: value);
    return Padding(
      padding: const EdgeInsets.only(bottom: 3),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          SizedBox(
            width: 62,
            child: Text(k, style: C.monoStyle(size: 11.5, color: C.faint)),
          ),
          const SizedBox(width: 8),
          Expanded(child: value),
        ],
      ),
    );
  }
}

enum KBtnKind { normal, accent, role, danger }

/// 按钮：[KBtnKind.accent] 实心身份色、[KBtnKind.role] 实心指定色、
/// [KBtnKind.danger] 红底红字、其余描边。[wide] 撑满父宽（右栏底部动作区）。
class KBtn extends StatelessWidget {
  const KBtn(
    this.label,
    this.onTap, {
    super.key,
    this.kind = KBtnKind.normal,
    this.wide = false,
    this.roleColor,
  });

  final String label;
  final VoidCallback? onTap;
  final KBtnKind kind;
  final bool wide;
  final Color? roleColor;

  @override
  Widget build(BuildContext context) {
    final solid = kind == KBtnKind.accent || kind == KBtnKind.role;
    final solidColor = kind == KBtnKind.role ? (roleColor ?? C.cyan) : C.cyan;
    final bg = kind == KBtnKind.danger
        ? C.redBg
        : (solid ? solidColor : C.panel2);
    final bd = kind == KBtnKind.danger
        ? C.redBd
        : (solid ? solidColor : C.line2);
    final fg = kind == KBtnKind.danger ? C.red : (solid ? C.onAccent : C.ink);
    final box = Container(
      padding: wide
          ? const EdgeInsets.symmetric(horizontal: 10, vertical: 7)
          : const EdgeInsets.symmetric(horizontal: 13, vertical: 3),
      alignment: Alignment.center,
      decoration: BoxDecoration(
        color: bg,
        border: Border.all(color: bd),
        borderRadius: BorderRadius.circular(6),
      ),
      child: Text(
        label,
        style: C.sansStyle(
          size: 11.5,
          color: fg,
          w: solid ? FontWeight.w600 : FontWeight.w400,
        ),
      ),
    );
    return Opacity(
      opacity: onTap == null ? 0.45 : 1,
      child: GestureDetector(
        onTap: onTap,
        child: wide ? SizedBox(width: double.infinity, child: box) : box,
      ),
    );
  }
}

/// 日志过滤片：圆角 6 描边；选中 = 身份色描边 + 文字 + 底色。
class KChip extends StatelessWidget {
  const KChip(this.label, {super.key, required this.on, required this.onTap});

  final String label;
  final bool on;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) => GestureDetector(
    onTap: onTap,
    child: Container(
      padding: const EdgeInsets.symmetric(horizontal: 11, vertical: 2),
      decoration: BoxDecoration(
        color: on ? C.cyanBg : Colors.transparent,
        border: Border.all(color: on ? C.cyan : C.line2),
        borderRadius: BorderRadius.circular(6),
      ),
      child: Text(
        label,
        style: C.sansStyle(size: 11.5, color: on ? C.cyan : C.dim),
      ),
    ),
  );
}

/// 整行提示条：冷却 / 预算风险 = 琥珀；异常 = 红。
class KWarnBar extends StatelessWidget {
  const KWarnBar(this.text, {super.key, this.bad = false});

  final String text;
  final bool bad;

  @override
  Widget build(BuildContext context) => Container(
    width: double.infinity,
    padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 6),
    decoration: BoxDecoration(
      color: bad ? C.redBg : C.amberBg,
      border: Border(bottom: BorderSide(color: bad ? C.redBd : C.amberBd)),
    ),
    child: Text(
      text,
      style: C.monoStyle(size: 11.5, color: bad ? C.red : C.amber),
    ),
  );
}

/// 状态点（一律另配文字标签）。
class KDot extends StatelessWidget {
  const KDot(this.color, {super.key, this.size = 7});

  final Color color;
  final double size;

  @override
  Widget build(BuildContext context) => Container(
    width: size,
    height: size,
    decoration: BoxDecoration(color: color, shape: BoxShape.circle),
  );
}

/// hover 底色原语（tab 与日志行共用）。
class KHover extends StatefulWidget {
  const KHover({super.key, required this.builder});

  final Widget Function(BuildContext context, bool hovered) builder;

  @override
  State<KHover> createState() => _KHoverState();
}

class _KHoverState extends State<KHover> {
  bool _hovered = false;

  @override
  Widget build(BuildContext context) => MouseRegion(
    onEnter: (_) => setState(() => _hovered = true),
    onExit: (_) => setState(() => _hovered = false),
    child: widget.builder(context, _hovered),
  );
}
