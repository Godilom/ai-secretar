import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../api.dart';
import '../l10n.dart';
import '../live.dart';
import '../models.dart';
import '../ui.dart';
import '../widgets/workspace/today_summary_card.dart';

/// Полный интерактивный календарь: сводка «Сегодня», просмотр по дням,
/// диапазон 1/7/14/30 дней, создание, редактирование, удаление, проверка конфликтов и свободные слоты.
class CalendarScreen extends StatefulWidget {
  const CalendarScreen({
    super.key,
    required this.api,
    this.settings,
    this.live,
    this.isActive = true,
    this.waitingCount = 0,
    this.urgentCount = 0,
    this.draftsCount = 0,
    this.onOpenInbox,
    this.onOpenUrgent,
    this.onOpenDrafts,
  });

  final ApiClient api;
  final UserSettings? settings;
  final LiveUpdates? live;
  final bool isActive;
  final int waitingCount;
  final int urgentCount;
  final int draftsCount;
  final VoidCallback? onOpenInbox;
  final VoidCallback? onOpenUrgent;
  final VoidCallback? onOpenDrafts;

  @override
  State<CalendarScreen> createState() => _CalendarScreenState();
}

class _CalendarScreenState extends State<CalendarScreen> {
  List<CalendarEvent>? _events;
  List<CalendarUnknownOp> _unknownOps = const [];
  String? _error;
  int _rangeDays = 7;
  int _request = 0;
  final Set<int> _busyOpIds = {};
  final Set<String> _busyEventIds = {};
  final _search = TextEditingController();
  StreamSubscription<AppEvent>? _liveSub;

  @override
  void initState() {
    super.initState();
    _load();
    _liveSub = widget.live?.stream.listen((e) {
      if (e.type.startsWith('calendar.') || e.type == 'resync') _load();
    });
  }

  @override
  void didUpdateWidget(covariant CalendarScreen oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (!oldWidget.isActive && widget.isActive) {
      _load();
    }
  }

  @override
  void dispose() {
    _liveSub?.cancel();
    _search.dispose();
    super.dispose();
  }

  S get _s => S.fromLanguage(widget.settings?.language);

  String _isoDate(DateTime d) =>
      '${d.year.toString().padLeft(4, '0')}-${d.month.toString().padLeft(2, '0')}-${d.day.toString().padLeft(2, '0')}';

  Future<void> _load() async {
    final request = ++_request;
    try {
      final now = DateTime.now();
      final events = _rangeDays == 7
          ? await widget.api.calendar()
          : await widget.api.calendar(
              from: _isoDate(now),
              to: _isoDate(
                _rangeDays == 1
                    ? now
                    : now.add(Duration(days: _rangeDays)),
              ),
            );
      final unknownOps = await widget.api.unknownCalendarOps();
      if (mounted && request == _request) {
        setState(() {
          _events = events;
          _unknownOps = unknownOps;
          _error = null;
        });
      }
    } on ApiException catch (e) {
      if (mounted && request == _request) setState(() => _error = e.message);
    }
  }

  Future<void> _openEditor({CalendarEvent? existing}) async {
    final saved = await showDialog<bool>(
      context: context,
      builder: (_) => _CalendarEventDialog(
        api: widget.api,
        s: _s,
        timezone: widget.settings?.timezone ?? 'Europe/Moscow',
        existing: existing,
      ),
    );
    if (saved == true) _load();
  }

  Future<void> _reconcileOp(
    CalendarUnknownOp op,
    String action, {
    bool apply = false,
  }) async {
    if (_busyOpIds.contains(op.id)) return;
    if (action != 'verify') {
      final confirmed = await showDialog<bool>(
        context: context,
        builder: (ctx) => AlertDialog(
          title: Text(_s.t('Подтвердить результат?', 'Confirm outcome?')),
          content: Text(
            action == 'confirm_applied'
                ? _s.t(
                    'Вы проверили, что операция выполнена?',
                    'Have you verified the operation was applied?',
                  )
                : _s.t(
                    'Вы проверили, что операция не выполнена? Повтор может создать дубликат.',
                    'Have you verified the operation was not applied? A retry may create a duplicate.',
                  ),
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(ctx, false),
              child: Text(_s.cancel),
            ),
            FilledButton(
              onPressed: () => Navigator.pop(ctx, true),
              child: Text(_s.t('Подтвердить', 'Confirm')),
            ),
          ],
        ),
      );
      if (!mounted || confirmed != true) return;
    }
    setState(() => _busyOpIds.add(op.id));
    try {
      final result = await widget.api.reconcileCalendarOp(
        op.id,
        op.revision,
        action,
        apply: apply,
      );
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
          content: Text(
            result['resolved'] == true
                ? _s.t(
                    'Операция календаря сверена',
                    'Calendar operation reconciled',
                  )
                : _s.t(
                    'Результат не подтверждён. Проверьте календарь вручную.',
                    'Outcome unconfirmed. Check the calendar manually.',
                  ),
          ),
        ),
      );
      _load();
    } on ApiException catch (e) {
      if (!mounted) return;
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text(e.message)));
    } finally {
      if (mounted) setState(() => _busyOpIds.remove(op.id));
    }
  }

  Future<void> _deleteEvent(CalendarEvent ev) async {
    if (ev.id.isEmpty || _busyEventIds.contains(ev.id)) return;
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(_s.t('Удалить событие?', 'Delete event?')),
        content: Text(ev.title),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: Text(_s.cancel),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(ctx, true),
            child: Text(_s.delete),
          ),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    setState(() => _busyEventIds.add(ev.id));
    try {
      await widget.api.deleteCalendarEvent(ev.id);
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text(_s.t('Событие удалено', 'Event deleted'))),
      );
      _load();
    } on ApiException catch (e) {
      if (!mounted) return;
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text(e.message)));
    } finally {
      if (mounted) setState(() => _busyEventIds.remove(ev.id));
    }
  }

  @override
  Widget build(BuildContext context) {
    final events = _events;
    final q = _search.text.trim().toLowerCase();
    final filtered = events
        ?.where(
          (e) =>
              q.isEmpty ||
              e.title.toLowerCase().contains(q) ||
              e.description.toLowerCase().contains(q),
        )
        .toList();

    final Widget body;
    if (filtered == null) {
      body = _error != null
          ? Center(
              child: EmptyState(
                icon: Icons.cloud_off,
                title: _error!,
                action: TextButton(onPressed: _load, child: Text(_s.retry)),
              ),
            )
          : const SkeletonList(count: 3);
    } else {
      final list = filtered.isEmpty
          ? RefreshIndicator(
              onRefresh: _load,
              child: ListView(
                children: [
                  EmptyState(
                    icon: Icons.event_available,
                    title: _s.t(
                      'На выбранный период событий нет',
                      'No events in selected range',
                    ),
                    subtitle: _s.t(
                      'Создайте событие вручную или подтвердите встречу из письма',
                      'Create an event manually or add a meeting from an email',
                    ),
                    action: FilledButton.icon(
                      onPressed: () => _openEditor(),
                      icon: const Icon(Icons.add, size: 18),
                      label: Text(_s.t('Новое событие', 'New event')),
                    ),
                  ),
                ],
              ),
            )
          : RefreshIndicator(
              onRefresh: _load,
              child: ListView(
                padding: const EdgeInsets.fromLTRB(16, 0, 16, 80),
                children: _byDay(filtered),
              ),
            );

      final todayIso = _isoDate(DateTime.now());
      final todayCount = events!
          .where((e) => e.start.length >= 10 && e.start.substring(0, 10) == todayIso)
          .length;

      final searchField = TextField(
        controller: _search,
        onChanged: (_) => setState(() {}),
        decoration: InputDecoration(
          hintText: _s.t('Поиск событий', 'Search events'),
          prefixIcon: const Icon(Icons.search, size: 20),
          isDense: true,
          suffixIcon: _search.text.isEmpty
              ? null
              : IconButton(
                  tooltip: _s.t('Очистить', 'Clear'),
                  icon: const Icon(Icons.close, size: 18),
                  onPressed: () {
                    _search.clear();
                    setState(() {});
                  },
                ),
        ),
      );

      final rangeSelector = SegmentedButton<int>(
        showSelectedIcon: false,
        style: const ButtonStyle(
          visualDensity: VisualDensity.compact,
          tapTargetSize: MaterialTapTargetSize.shrinkWrap,
        ),
        segments: [
          ButtonSegment(value: 1, label: Text(_s.t('Сегодня', 'Today'))),
          ButtonSegment(value: 7, label: Text(_s.t('7д', '7d'))),
          ButtonSegment(value: 14, label: Text(_s.t('14д', '14d'))),
          ButtonSegment(value: 30, label: Text(_s.t('30д', '30d'))),
        ],
        selected: {_rangeDays},
        onSelectionChanged: (v) {
          setState(() => _rangeDays = v.first);
          _load();
        },
      );

      body = CenteredContent(
        child: Column(
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 4, 16, 8),
              child: LayoutBuilder(
                builder: (context, constraints) {
                  if (constraints.maxWidth < 540) {
                    return Column(
                      crossAxisAlignment: CrossAxisAlignment.stretch,
                      children: [
                        searchField,
                        const SizedBox(height: 8),
                        rangeSelector,
                      ],
                    );
                  }
                  return Row(
                    children: [
                      Expanded(child: searchField),
                      const SizedBox(width: 8),
                      rangeSelector,
                    ],
                  );
                },
              ),
            ),
            if (widget.settings != null)
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 0, 16, 6),
                child: Row(
                  children: [
                    Icon(
                      Icons.public,
                      size: 14,
                      color: Theme.of(context).colorScheme.onSurfaceVariant,
                    ),
                    const SizedBox(width: 6),
                    Expanded(
                      child: Text(
                        '${_s.t("Часовой пояс", "Timezone")}: ${widget.settings!.timezone}',
                        overflow: TextOverflow.ellipsis,
                        style: Theme.of(context).textTheme.bodySmall?.copyWith(
                          color: Theme.of(context).colorScheme.onSurfaceVariant,
                        ),
                      ),
                    ),
                  ],
                ),
              ),
            if (_rangeDays == 1 ||
                widget.onOpenInbox != null ||
                todayCount > 0)
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 2, 16, 6),
                child: TodaySummaryCard(
                  s: _s,
                  todayEventsCount: todayCount,
                  waitingCount: widget.waitingCount,
                  urgentCount: widget.urgentCount,
                  draftsCount: widget.draftsCount,
                  onOpenInbox: widget.onOpenInbox,
                  onOpenUrgent: widget.onOpenUrgent,
                  onOpenDrafts: widget.onOpenDrafts,
                ),
              ),
            if (_error != null)
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 4, 16, 6),
                child: InlineAlert(
                  icon: Icons.cloud_off,
                  message: _error!,
                  actionLabel: _s.retry,
                  onAction: _load,
                ),
              ),
            if (_unknownOps.isNotEmpty)
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 4, 16, 6),
                child: SectionCard(
                  icon: Icons.warning_amber_rounded,
                  title: _s.t(
                    'Неподтверждённые операции календаря (${_unknownOps.length})',
                    'Uncertain calendar operations (${_unknownOps.length})',
                  ),
                  child: Column(
                    children: [
                      for (final op in _unknownOps)
                        Padding(
                          padding: const EdgeInsets.only(bottom: 6),
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            children: [
                              Text(
                                '${op.operation}: ${op.title.isEmpty ? op.eventId : op.title}',
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                              ),
                              Wrap(
                                children: [
                                  TextButton(
                                    onPressed: _busyOpIds.contains(op.id)
                                        ? null
                                        : () => _reconcileOp(
                                            op,
                                            'verify',
                                            apply: true,
                                          ),
                                    child: Text(_s.t('Проверить', 'Verify')),
                                  ),
                                  TextButton(
                                    onPressed: _busyOpIds.contains(op.id)
                                        ? null
                                        : () => _reconcileOp(
                                            op,
                                            'confirm_not_applied',
                                          ),
                                    child: Text(
                                      _s.t('Не выполнено', 'Not applied'),
                                    ),
                                  ),
                                  TextButton(
                                    onPressed: _busyOpIds.contains(op.id)
                                        ? null
                                        : () => _reconcileOp(
                                            op,
                                            'confirm_applied',
                                          ),
                                    child: Text(_s.t('Выполнено', 'Applied')),
                                  ),
                                ],
                              ),
                            ],
                          ),
                        ),
                    ],
                  ),
                ),
              ),
            Expanded(child: list),
          ],
        ),
      );
    }

    return Scaffold(
      appBar: AppBar(
        title: Text(_s.navCalendar),
        actions: [
          IconButton(
            tooltip: _s.t('Новое событие', 'New event'),
            onPressed: () => _openEditor(),
            icon: const Icon(Icons.add),
          ),
          IconButton(
            tooltip: _s.refresh,
            onPressed: _load,
            icon: const Icon(Icons.refresh),
          ),
          const SizedBox(width: 4),
        ],
      ),
      body: body,
    );
  }

  List<Widget> _byDay(List<CalendarEvent> events) {
    final theme = Theme.of(context);
    final children = <Widget>[];
    String? day;
    for (final e in events) {
      final start = parseLocal(e.start);
      final d = e.start.length >= 10 ? e.start.substring(0, 10) : e.start;
      if (d != day) {
        day = d;
        children.add(
          Padding(
            padding: const EdgeInsets.fromLTRB(4, 14, 4, 6),
            child: Text(
              start != null
                  ? dayTitle(start, isEn: _s.isEn)
                  : '${e.weekday}, $d',
              style: theme.textTheme.titleSmall?.copyWith(
                fontWeight: FontWeight.w700,
                color: theme.colorScheme.primary,
              ),
            ),
          ),
        );
      } else {
        children.add(const SizedBox(height: 8));
      }
      children.add(
        _EventCard(
          event: e,
          isEn: _s.isEn,
          onEdit: e.id.isNotEmpty ? () => _openEditor(existing: e) : null,
          onDelete: e.id.isNotEmpty ? () => _deleteEvent(e) : null,
        ),
      );
    }
    return children;
  }
}

class _EventCard extends StatelessWidget {
  const _EventCard({
    required this.event,
    required this.isEn,
    this.onEdit,
    this.onDelete,
  });

  final CalendarEvent event;
  final bool isEn;
  final VoidCallback? onEdit;
  final VoidCallback? onDelete;

  static String _time(String s) => s.length >= 16 ? s.substring(11, 16) : s;
  static String _day(String s) => s.length >= 10 ? s.substring(0, 10) : '';

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final s = theme.colorScheme;
    final startDay = _day(event.start);
    final endDay = _day(event.end);
    final isMultiDay =
        startDay.isNotEmpty && endDay.isNotEmpty && startDay != endDay;
    return Card(
      child: IntrinsicHeight(
        child: Row(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(14, 12, 12, 12),
              child: Column(
                mainAxisAlignment: MainAxisAlignment.center,
                children: [
                  Text(
                    _time(event.start),
                    style: theme.textTheme.titleSmall?.copyWith(
                      fontWeight: FontWeight.w700,
                    ),
                  ),
                  Text(
                    _time(event.end),
                    style: theme.textTheme.bodySmall?.copyWith(
                      color: s.onSurfaceVariant,
                    ),
                  ),
                ],
              ),
            ),
            Container(
              width: 3,
              margin: const EdgeInsets.symmetric(vertical: 10),
              decoration: BoxDecoration(
                color: s.primary,
                borderRadius: BorderRadius.circular(2),
              ),
            ),
            Expanded(
              child: Padding(
                padding: const EdgeInsets.all(12),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  mainAxisAlignment: MainAxisAlignment.center,
                  children: [
                    Text(
                      event.title.isEmpty
                          ? (isEn ? '(untitled)' : '(без названия)')
                          : event.title,
                      style: theme.textTheme.titleSmall?.copyWith(
                        fontWeight: FontWeight.w600,
                      ),
                    ),
                    if (isMultiDay) ...[
                      const SizedBox(height: 4),
                      Pill(
                        label: '$startDay → $endDay',
                        bg: s.secondaryContainer,
                        fg: s.onSecondaryContainer,
                      ),
                    ],
                    if (event.description.isNotEmpty) ...[
                      const SizedBox(height: 2),
                      Text(
                        event.description,
                        maxLines: 2,
                        overflow: TextOverflow.ellipsis,
                        style: theme.textTheme.bodySmall?.copyWith(
                          color: s.onSurfaceVariant,
                        ),
                      ),
                    ],
                  ],
                ),
              ),
            ),
            if (onEdit != null)
              IconButton(
                tooltip: isEn ? 'Edit' : 'Изменить',
                constraints: const BoxConstraints(minWidth: 38, minHeight: 38),
                padding: const EdgeInsets.all(6),
                icon: const Icon(Icons.edit_outlined, size: 18),
                onPressed: onEdit,
              ),
            if (onDelete != null)
              IconButton(
                tooltip: isEn ? 'Delete' : 'Удалить',
                constraints: const BoxConstraints(minWidth: 38, minHeight: 38),
                padding: const EdgeInsets.all(6),
                icon: const Icon(Icons.delete_outline, size: 18),
                onPressed: onDelete,
              ),
          ],
        ),
      ),
    );
  }
}

class _CalendarEventDialog extends StatefulWidget {
  const _CalendarEventDialog({
    required this.api,
    required this.s,
    required this.timezone,
    this.existing,
  });

  final ApiClient api;
  final S s;
  final String timezone;
  final CalendarEvent? existing;

  @override
  State<_CalendarEventDialog> createState() => _CalendarEventDialogState();
}

class _CalendarEventDialogState extends State<_CalendarEventDialog> {
  late final _title = TextEditingController(text: widget.existing?.title ?? '');
  late final _date = TextEditingController(
    text: widget.existing != null && widget.existing!.start.length >= 10
        ? widget.existing!.start.substring(0, 10)
        : _todayIso(),
  );
  late final _endDate = TextEditingController(
    text: widget.existing != null && widget.existing!.end.length >= 10
        ? widget.existing!.end.substring(0, 10)
        : (widget.existing != null && widget.existing!.start.length >= 10
              ? widget.existing!.start.substring(0, 10)
              : _todayIso()),
  );
  bool _endDateTouched = false;
  late final _startTime = TextEditingController(
    text: widget.existing != null && widget.existing!.start.length >= 16
        ? widget.existing!.start.substring(11, 16)
        : '10:00',
  );
  late final _endTime = TextEditingController(
    text: widget.existing != null && widget.existing!.end.length >= 16
        ? widget.existing!.end.substring(11, 16)
        : '11:00',
  );
  late final _desc = TextEditingController(
    text: widget.existing?.description ?? '',
  );

  bool _saving = false;
  bool _allowConflicts = false;
  String? _error;
  List<CalendarEvent> _conflicts = const [];
  List<FreeSlot> _freeSlots = const [];

  @override
  void initState() {
    super.initState();
    _date.addListener(() {
      if (!_endDateTouched) _endDate.text = _date.text;
    });
    for (final field in [_date, _endDate, _startTime, _endTime]) {
      field.addListener(() {
        setState(() {
          _allowConflicts = false;
          _conflicts = const [];
          _freeSlots = const [];
        });
      });
    }
  }

  static String _todayIso() {
    final d = DateTime.now().add(const Duration(days: 1));
    return '${d.year.toString().padLeft(4, '0')}-${d.month.toString().padLeft(2, '0')}-${d.day.toString().padLeft(2, '0')}';
  }

  @override
  void dispose() {
    _title.dispose();
    _date.dispose();
    _endDate.dispose();
    _startTime.dispose();
    _endTime.dispose();
    _desc.dispose();
    super.dispose();
  }

  String get _fullStart => '${_date.text.trim()} ${_startTime.text.trim()}';
  String get _fullEnd =>
      '${_endDate.text.trim().isEmpty ? _date.text.trim() : _endDate.text.trim()} ${_endTime.text.trim()}';

  Future<void> _checkConflictsAndSlots() async {
    if (_saving) return;
    setState(() {
      _saving = true;
      _error = null;
    });
    try {
      final interval = (_fullStart, _fullEnd);
      final res = await widget.api.checkCalendarConflicts(
        start: _fullStart,
        end: _fullEnd,
        excludeEventId: widget.existing?.id,
      );
      if (!mounted || interval != (_fullStart, _fullEnd)) return;
      final slots = await widget.api.findFreeSlots(
        date: _date.text.trim(),
        durationMinutes: 60,
      );
      if (mounted && interval == (_fullStart, _fullEnd)) {
        setState(() {
          _allowConflicts = false;
          _conflicts = res.conflicts;
          _freeSlots = slots.take(4).toList();
        });
      }
    } on ApiException catch (e) {
      if (mounted) setState(() => _error = e.message);
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  Future<void> _submit() async {
    if (_saving) return;
    if (_title.text.trim().isEmpty) {
      setState(
        () => _error = widget.s.t(
          'Укажите название события',
          'Title is required',
        ),
      );
      return;
    }
    setState(() {
      _saving = true;
      _error = null;
    });
    try {
      if (widget.existing == null) {
        await widget.api.createCalendarEvent(
          title: _title.text.trim(),
          start: _fullStart,
          end: _fullEnd,
          description: _desc.text.trim(),
          allowConflicts: _allowConflicts,
          timezone: widget.timezone,
        );
      } else {
        await widget.api.updateCalendarEvent(
          widget.existing!.id,
          title: _title.text.trim(),
          start: _fullStart,
          end: _fullEnd,
          description: _desc.text.trim(),
          expectedRevision: widget.existing!.revision,
          allowConflicts: _allowConflicts,
        );
      }
      if (mounted) Navigator.pop(context, true);
    } on ApiException catch (e) {
      if (mounted) {
        setState(() {
          _error = e.message;
          if (e.statusCode == 409) _allowConflicts = false;
        });
      }
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final s = widget.s;
    return AlertDialog(
      title: Text(
        widget.existing == null
            ? s.t('Новое событие', 'New Event')
            : s.t('Изменить событие', 'Edit Event'),
      ),
      content: ResponsiveDialogContent(
        maxWidth: 440,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            TextField(
              controller: _title,
              decoration: InputDecoration(
                labelText: s.t('Название', 'Title'),
              ),
            ),
            const SizedBox(height: 10),
            ResponsiveFieldPair(
              first: TextField(
                controller: _date,
                decoration: InputDecoration(
                  labelText: s.t('Дата начала', 'Start date'),
                ),
              ),
              second: TextField(
                controller: _endDate,
                onChanged: (_) => _endDateTouched = true,
                decoration: InputDecoration(
                  labelText: s.t('Дата окончания', 'End date'),
                ),
              ),
            ),
            const SizedBox(height: 10),
            ResponsiveFieldPair(
              first: TextField(
                controller: _startTime,
                decoration: InputDecoration(
                  labelText: s.t('Начало (ЧЧ:ММ)', 'Start (HH:MM)'),
                ),
              ),
              second: TextField(
                controller: _endTime,
                decoration: InputDecoration(
                  labelText: s.t('Конец (ЧЧ:ММ)', 'End (HH:MM)'),
                ),
              ),
            ),
            const SizedBox(height: 10),
            TextField(
              controller: _desc,
              minLines: 2,
              maxLines: 4,
              decoration: InputDecoration(
                labelText: s.t('Описание', 'Description'),
              ),
            ),
            const SizedBox(height: 10),
            Wrap(
              children: [
                OutlinedButton.icon(
                  onPressed: _saving ? null : _checkConflictsAndSlots,
                  icon: const Icon(Icons.event_busy, size: 16),
                  label: Text(s.t('Проверить конфликты', 'Check conflicts')),
                ),
              ],
            ),
            if (_conflicts.isNotEmpty) ...[
              const SizedBox(height: 10),
              InlineAlert(
                title: s.t('Найдены пересечения', 'Conflicts detected'),
                message: _conflicts
                    .map((c) => '• ${c.title} (${c.start}–${c.end})')
                    .join('\n'),
              ),
              CheckboxListTile(
                contentPadding: EdgeInsets.zero,
                value: _allowConflicts,
                onChanged: (v) =>
                    setState(() => _allowConflicts = v ?? false),
                title: Text(
                  s.t(
                    'Всё равно создать с пересечением',
                    'Allow overlapping event anyway',
                  ),
                  style: const TextStyle(fontSize: 13),
                ),
              ),
            ],
            if (_freeSlots.isNotEmpty) ...[
              const SizedBox(height: 8),
              Text(
                s.t(
                  'Свободные слоты на этот день:',
                  'Free slots on this day:',
                ),
                style: const TextStyle(
                  fontSize: 12,
                  fontWeight: FontWeight.w600,
                ),
              ),
              const SizedBox(height: 6),
              Wrap(
                spacing: 6,
                runSpacing: 6,
                children: [
                  for (final slot in _freeSlots)
                    ActionChip(
                      label: Text(
                        '${slot.start.length >= 16 ? slot.start.substring(11, 16) : slot.start}'
                        '–${slot.end.length >= 16 ? slot.end.substring(11, 16) : slot.end}',
                      ),
                      onPressed: () => setState(() {
                        if (slot.start.length >= 16) {
                          _startTime.text = slot.start.substring(11, 16);
                        }
                        if (slot.end.length >= 16) {
                          _endTime.text = slot.end.substring(11, 16);
                        }
                      }),
                    ),
                ],
              ),
            ],
            if (_error != null) ...[
              const SizedBox(height: 10),
              InlineAlert(message: _error!),
            ],
          ],
        ),
      ),
      actions: [
        TextButton(
          onPressed: _saving ? null : () => Navigator.pop(context, false),
          child: Text(s.cancel),
        ),
        FilledButton(
          onPressed: _saving ? null : _submit,
          child: _saving
              ? const SizedBox(
                  width: 16,
                  height: 16,
                  child: CircularProgressIndicator(strokeWidth: 2),
                )
              : Text(s.save),
        ),
      ],
    );
  }
}
