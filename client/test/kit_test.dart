import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:tether_desktop_gui/theme.dart';
import 'package:tether_desktop_gui/ui/kit.dart';

BoxDecoration decOf(WidgetTester tester, Finder f) =>
    tester.widget<Container>(f).decoration! as BoxDecoration;

Finder btnBox(String key) =>
    find.descendant(of: find.byKey(Key(key)), matching: find.byType(Container)).first;

void main() {
  Future<void> pump(WidgetTester tester, Widget child) async {
    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(body: Center(child: SizedBox(width: 300, child: child))),
    ));
    await tester.pump();
  }

  testWidgets('KCard draws a titled row with a line2 border and no shadow', (tester) async {
    await pump(tester, const KCard(title: 'LINK', children: [Text('内容')]));
    expect(find.text('LINK'), findsOneWidget);
    expect(find.text('内容'), findsOneWidget);
    final card = find.descendant(of: find.byType(KCard), matching: find.byType(Container)).first;
    final dec = decOf(tester, card);
    expect(dec.border, Border.all(color: C.line2));
    expect(dec.borderRadius, BorderRadius.circular(8));
    expect(dec.boxShadow, isNull);
  });

  testWidgets('Kv keeps a 62px key column and cuts long values with a tooltip', (tester) async {
    await pump(tester, const Kv('sid', 'fe7465793df5b10410aabbcc', cut: true));
    final key = tester.widget<SizedBox>(
        find.descendant(of: find.byType(Kv), matching: find.byType(SizedBox)).first);
    expect(key.width, 62);
    expect(find.byType(Tooltip), findsOneWidget);
    final value = tester.widget<Text>(find.text('fe7465793df5b10410aabbcc'));
    expect(value.maxLines, 1);
    expect(value.overflow, TextOverflow.ellipsis);
  });

  testWidgets('KBtn accent is solid cyan with onAccent text; danger is red on redBg',
      (tester) async {
    await pump(tester, Column(children: [
      KBtn('主操作', () {}, key: const Key('solid'), kind: KBtnKind.accent),
      KBtn('危险', () {}, key: const Key('danger'), kind: KBtnKind.danger),
      KBtn('次要', () {}, key: const Key('plain')),
    ]));
    expect(decOf(tester, btnBox('solid')).color, C.cyan);
    expect(tester.widget<Text>(find.text('主操作')).style!.color, C.onAccent);
    expect(decOf(tester, btnBox('danger')).color, C.redBg);
    expect(tester.widget<Text>(find.text('危险')).style!.color, C.red);
    expect(decOf(tester, btnBox('plain')).color, C.panel2);
    expect(tester.widget<Text>(find.text('次要')).style!.color, C.ink);
  });

  testWidgets('KBtn wide fills the parent width', (tester) async {
    await pump(tester, KBtn('撑满', () {}, key: const Key('wide'), wide: true));
    expect(tester.getSize(find.byKey(const Key('wide'))).width, 300);
  });

  testWidgets('KChip marks the active filter with the cyan border and tint', (tester) async {
    await pump(tester, Row(children: [
      KChip('全部', key: const Key('on'), on: true, onTap: () {}),
      KChip('命令', key: const Key('off'), on: false, onTap: () {}),
    ]));
    expect(decOf(tester, btnBox('on')).color, C.cyanBg);
    expect(decOf(tester, btnBox('on')).border, Border.all(color: C.cyan));
    expect(decOf(tester, btnBox('off')).border, Border.all(color: C.line2));
  });

  testWidgets('KWarnBar switches between amber and red families', (tester) async {
    await pump(tester, const Column(children: [
      KWarnBar('冷却中', key: Key('warn')),
      KWarnBar('异常', key: Key('bad'), bad: true),
    ]));
    expect(decOf(tester, btnBox('warn')).color, C.amberBg);
    expect(decOf(tester, btnBox('bad')).color, C.redBg);
  });
}