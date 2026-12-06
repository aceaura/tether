import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:tether_desktop_gui/agent/models.dart';
import 'package:tether_desktop_gui/state/log_source.dart';
import 'package:tether_desktop_gui/theme.dart';
import 'package:tether_desktop_gui/ui/log_view.dart';

class FakeLogSource extends ChangeNotifier implements LogSource {
  FakeLogSource(this._logs);

  final List<LogEvent> _logs;
  String _filter = 'all';

  @override
  List<LogEvent> get filteredLogs =>
      _filter == 'all' ? _logs : _logs.where((e) => e.tag.name == _filter).toList();

  @override
  String get filter => _filter;

  @override
  void setFilter(String f) {
    _filter = f;
    notifyListeners();
  }
}

void main() {
  testWidgets('input row renders the key/mouse detail above the purpose', (tester) async {
    final now = DateTime.utc(2026, 12, 5, 10);
    final source = FakeLogSource([
      LogEvent(now, LogTag.input, 'injected=4 · 12ms',
          purpose: '点开设置', inputDetail: '按键 ctrl+c；鼠标左键点击（640,400）'),
    ]);

    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(body: LogView(source: source)),
    ));
    await tester.pump();

    expect(find.byKey(const Key('log-input-detail')), findsOneWidget);
    expect(find.text('键鼠：按键 ctrl+c；鼠标左键点击（640,400）'), findsOneWidget);
    expect(find.byKey(const Key('log-purpose')), findsOneWidget);
  });

  testWidgets('a row without a detail shows no detail line', (tester) async {
    final source = FakeLogSource([
      LogEvent(DateTime.utc(2026, 12, 5, 10), LogTag.input, 'injected=1 · 4ms'),
    ]);

    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(body: LogView(source: source)),
    ));
    await tester.pump();

    expect(find.byKey(const Key('log-input-detail')), findsNothing);
  });

  testWidgets('a result row shows its command and the multi-line reply body', (tester) async {
    final source = FakeLogSource([
      LogEvent(DateTime.utc(2026, 12, 5, 10), LogTag.result, 'result id=abc · exit=0 · 21B',
          cmdText: 'echo hi', body: 'stdout:\nhi\nthere'),
    ]);

    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(body: LogView(source: source)),
    ));
    await tester.pump();

    expect(find.byKey(const Key('log-result-cmd')), findsOneWidget);
    expect(find.text('命令：echo hi'), findsOneWidget);
    expect(find.byKey(const Key('log-result-body')), findsOneWidget);
    expect(find.text('stdout:\nhi\nthere'), findsOneWidget);
  });
}
