import 'dart:io';

import 'package:material_ui/material_ui.dart';

import '../agent/models.dart';
import '../state/log_source.dart';
import '../theme.dart';
import 'format.dart';

class LogView extends StatefulWidget {
  const LogView({super.key, required this.source});
  final LogSource source;

  @override
  State<LogView> createState() => _LogViewState();
}

class _LogViewState extends State<LogView> {
  final ScrollController _sc = ScrollController();
  bool _atBottom = true;
  int _lastCount = 0;
  String _lastFilter = 'all';

  @override
  void initState() {
    super.initState();
    _sc.addListener(() {
      if (!_sc.hasClients) return;
      final at = _sc.position.pixels >= _sc.position.maxScrollExtent - 24;
      if (at != _atBottom) setState(() => _atBottom = at);
    });
    widget.source.addListener(_onSource);
  }

  @override
  void dispose() {
    widget.source.removeListener(_onSource);
    _sc.dispose();
    super.dispose();
  }

  void _onSource() {
    final c = widget.source;
    final n = c.filteredLogs.length;
    final changed = n != _lastCount || c.filter != _lastFilter;
    _lastCount = n;
    _lastFilter = c.filter;
    if (!changed || !_atBottom) return;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted || !_sc.hasClients) return;
      _sc.jumpTo(_sc.position.maxScrollExtent);
    });
  }

  void _jump() {
    if (!_sc.hasClients) return;
    _sc.jumpTo(_sc.position.maxScrollExtent);
    setState(() => _atBottom = true);
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.source;
    final logs = c.filteredLogs;
    return Column(
      children: [
        Container(
          height: 40,
          padding: const EdgeInsets.symmetric(horizontal: 12),
          decoration: const BoxDecoration(
            color: C.panel,
            border: Border(bottom: BorderSide(color: C.line)),
          ),
          child: Row(
            children: [
              _chip('all', '全部'),
              const SizedBox(width: 8),
              _chip('cmd', '命令'),
              const SizedBox(width: 8),
              _chip('input', '键鼠'),
              const SizedBox(width: 8),
              _chip('screen', '截屏'),
              const SizedBox(width: 8),
              _chip('warn', '告警'),
              const Spacer(),
              Text('${logs.length} 行', style: C.monoStyle(size: 11.5, color: C.faint)),
            ],
          ),
        ),
        Expanded(
          child: Stack(
            children: [
              Scrollbar(
                controller: _sc,
                thumbVisibility: true,
                child: ListView.builder(
                  key: const Key('log-list'),
                  controller: _sc,
                  padding: const EdgeInsets.symmetric(vertical: 6),
                  itemCount: logs.length,
                  itemBuilder: (context, i) => _row(logs[i]),
                ),
              ),
              if (!_atBottom)
                Positioned(
                  right: 18,
                  bottom: 14,
                  child: GestureDetector(
                    key: const Key('jump-bottom'),
                    onTap: _jump,
                    child: Container(
                      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 7),
                      decoration: BoxDecoration(
                        color: C.cyanDk,
                        border: Border.all(color: C.cyan),
                        borderRadius: BorderRadius.circular(16),
                      ),
                      child: Text('↓ 回到底部', style: C.sansStyle(size: 12, color: C.cyan)),
                    ),
                  ),
                ),
            ],
          ),
        ),
      ],
    );
  }

  Widget _chip(String value, String label) {
    final on = widget.source.filter == value;
    return GestureDetector(
      key: Key('chip-$value'),
      onTap: () => widget.source.setFilter(value),
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 4),
        decoration: BoxDecoration(
          color: on ? C.cyanDk : Colors.transparent,
          border: Border.all(color: on ? C.cyan : C.line2),
          borderRadius: BorderRadius.circular(12),
        ),
        child: Text(label, style: C.sansStyle(size: 12, color: on ? C.cyan : C.dim)),
      ),
    );
  }

  Widget _row(LogEvent e) {
    final purpose = e.purpose;
    final detail = e.inputDetail;
    final thumb = e.thumbPath;
    final cmdText = e.cmdText;
    final body = e.body;
    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 2),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          SizedBox(width: 62, child: Text(fmtClock(e.ts), style: C.monoStyle(size: 11, color: C.faint))),
          Container(
            width: 58,
            margin: const EdgeInsets.only(right: 8),
            padding: const EdgeInsets.symmetric(vertical: 1),
            alignment: Alignment.center,
            decoration: BoxDecoration(
              color: tagColor(e.tag).withValues(alpha: 0.12),
              borderRadius: BorderRadius.circular(3),
            ),
            child: Text(e.tag.name, style: C.monoStyle(size: 10.5, color: tagColor(e.tag), w: FontWeight.w600)),
          ),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                SelectableText(e.msg,
                    style: C.monoStyle(size: 12.5, color: e.tag == LogTag.err ? C.red : C.ink)),
                if (cmdText != null && cmdText.isNotEmpty)
                  Padding(
                    padding: const EdgeInsets.only(top: 2, bottom: 2),
                    child: SelectableText('命令：$cmdText',
                        key: const Key('log-result-cmd'), style: C.monoStyle(size: 12.5, color: C.dim)),
                  ),
                if (body != null && body.isNotEmpty) _body(body),
                if (detail != null && detail.isNotEmpty)
                  Padding(
                    padding: const EdgeInsets.only(top: 2, bottom: 2),
                    child: SelectableText('键鼠：$detail',
                        key: const Key('log-input-detail'), style: C.sansStyle(size: 13, color: C.ink)),
                  ),
                if (purpose != null && purpose.isNotEmpty)
                  Padding(
                    padding: const EdgeInsets.only(top: 2, bottom: 2),
                    child: SelectableText('目的：$purpose',
                        key: const Key('log-purpose'), style: C.sansStyle(size: 13, color: C.ink)),
                  ),
                if (thumb != null && thumb.isNotEmpty) _thumb(thumb),
              ],
            ),
          ),
        ],
      ),
    );
  }

  /// result 的回复正文：原样多行显示，超过日志上限的部分已在解析时标成「+N 字符」。
  Widget _body(String body) => Padding(
        padding: const EdgeInsets.only(top: 4, bottom: 4),
        child: Container(
          width: double.infinity,
          padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 6),
          decoration: BoxDecoration(
            color: C.panel2,
            border: Border.all(color: C.line),
            borderRadius: BorderRadius.circular(4),
          ),
          child: SelectableText(body,
              key: const Key('log-result-body'), style: C.monoStyle(size: 12, color: C.ink)),
        ),
      );

  Widget _thumb(String path) => Padding(
        padding: const EdgeInsets.only(top: 4, bottom: 4),
        child: ClipRRect(
          borderRadius: BorderRadius.circular(6),
          child: Container(
            key: const Key('log-thumb'),
            width: 240,
            height: 135,
            decoration: BoxDecoration(
              color: C.panel2,
              border: Border.all(color: C.line2),
              borderRadius: BorderRadius.circular(6),
            ),
            child: Image.file(
              File(path),
              fit: BoxFit.cover,
              errorBuilder: (_, _, _) => Center(
                child: Text('缩略图已清理', style: C.monoStyle(size: 11, color: C.faint)),
              ),
            ),
          ),
        ),
      );
}
