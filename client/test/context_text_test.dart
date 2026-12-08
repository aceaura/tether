import 'package:flutter_test/flutter_test.dart';
import 'package:tether_desktop_gui/agent/models.dart';
import 'package:tether_desktop_gui/services/context_text.dart';

void main() {
  const home = r'C:\desktop-home';

  ControllerState state() => ControllerState()
    ..sessionName = 'test'
    ..sid = 'eccbe12b6f9d8ddb20c2aec1a'
    ..host = 'GDH260920664'
    ..os = 'windows'
    ..arch = 'amd64'
    ..mode = 'gui'
    ..shell = 'powershell'
    ..relay = 'tether1:ap-east-1:secret';

  test('context text tells the harness to take over the paired session', () {
    final text = buildContextText(state(), home: home);
    expect(text, contains('不要重新 connect'));
    expect(text, contains('不要换 TETHER_HOME'));
    expect(text, contains('| TETHER_HOME | `C:\\desktop-home` |'));
    expect(text, contains('| target | `test` |'));
    expect(text, contains('| sid | `eccbe12b6f9d8ddb20c2aec1a` |'));
    expect(text, contains('tether-control ls --json'));
    expect(text, contains('`--target test`'));
    expect(text, contains('--purpose'));
  });

  test('relay token never leaves the UI', () {
    expect(buildContextText(state(), home: home), isNot(contains('secret')));
    expect(
      buildContextText(state(), home: home),
      isNot(contains('tether1:ap-east-1')),
    );
  });

  test('cli path hint appears only when a binary was resolved', () {
    expect(
      buildContextText(
        state(),
        home: home,
        cliPath: r'C:\bin\tether-control.exe',
      ),
      contains(r'C:\bin\tether-control.exe'),
    );
    expect(buildContextText(state(), home: home), isNot(contains('不在 PATH')));
  });

  test('shell mode forbids input and screen', () {
    final text = buildContextText(state()..mode = 'shell', home: home);
    expect(text, contains('不要发 `input` / `screen`'));
  });

  test('unpaired session yields a reconnect hint instead of facts', () {
    final text = buildContextText(ControllerState(), home: home);
    expect(text, contains('当前没有已配对的远端会话'));
    expect(text, isNot(contains('ls --json')));
  });

  test('exit 8 is split into timeout vs offline so the harness never reconnects on a timeout', () {
    final text = buildContextText(state(), home: home);
    expect(text, contains('exit 3'));
    expect(text, contains('[note] command timed out'));
    expect(text, contains('命令超时'));
    expect(text, contains('不要自行 connect'));
  });
}
