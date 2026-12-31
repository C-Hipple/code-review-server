use ratatui::{
    layout::{Constraint, Direction, Layout, Rect},
    style::{Color, Modifier, Style},
    text::{Line, Span},
    widgets::{Block, Borders, List, ListItem, ListState, Paragraph, Wrap},
    Frame,
};

use crate::app::{App, View};

pub fn draw(f: &mut Frame, app: &mut App) {
    let chunks = Layout::default()
        .direction(Direction::Vertical)
        .constraints([
            Constraint::Length(1), // title bar
            Constraint::Min(1),    // main content
            Constraint::Length(1), // status bar
            Constraint::Length(1), // help bar
        ])
        .split(f.area());

    draw_title_bar(f, chunks[0], app);

    match app.view {
        View::Sections => draw_sections(f, chunks[1], app),
        View::PRDetail => draw_pr_detail(f, chunks[1], app),
        View::PluginSelector => draw_plugin_selector(f, chunks[1], app),
        View::PluginOutput => draw_plugin_output(f, chunks[1], app),
    }

    draw_status_bar(f, chunks[2], app);
    draw_help_bar(f, chunks[3], app);
}

fn draw_title_bar(f: &mut Frame, area: Rect, _app: &mut App) {
    let title = Paragraph::new(" Code Review Server — TUI").style(
        Style::default()
            .fg(Color::White)
            .bg(Color::DarkGray)
            .add_modifier(Modifier::BOLD),
    );
    f.render_widget(title, area);
}

fn draw_status_bar(f: &mut Frame, area: Rect, app: &mut App) {
    let status = Paragraph::new(format!(" {}", app.status_msg))
        .style(Style::default().fg(Color::Yellow).bg(Color::DarkGray));
    f.render_widget(status, area);
}

fn draw_help_bar(f: &mut Frame, area: Rect, app: &mut App) {
    let help_text = match app.view {
        View::Sections => " j/k: navigate  Tab/Enter: collapse/expand  Enter/l: open PR  o: browser  r: refresh  q: quit",
        View::PRDetail => " j/k: scroll  d/u: page  g/G: top/bottom  p: plugin selector  P: all plugins  o: browser  r: sync  q/h: back",
        View::PluginSelector => " j/k: navigate  g/G: top/bottom  Enter/l: view plugin  q/h: back",
        View::PluginOutput => " j/k: scroll  d/u: page  g/G: top/bottom  q/h: back",
    };
    let help = Paragraph::new(help_text).style(Style::default().fg(Color::Cyan).bg(Color::Black));
    f.render_widget(help, area);
}

fn draw_sections(f: &mut Frame, area: Rect, app: &mut App) {
    let mut items: Vec<ListItem> = Vec::new();
    let mut row_index = 0;

    for section in &app.sections {
        // Section header
        let is_selected = row_index == app.list_cursor;
        let header_style = if is_selected {
            Style::default()
                .fg(Color::White)
                .bg(Color::Blue)
                .add_modifier(Modifier::BOLD)
        } else {
            Style::default()
                .fg(Color::Cyan)
                .add_modifier(Modifier::BOLD)
        };
        let arrow = if section.collapsed { "▶" } else { "▼" };
        let header_text = format!("{} {} ({})", arrow, section.name, section.items.len());
        items.push(ListItem::new(Line::from(Span::styled(
            header_text,
            header_style,
        ))));
        row_index += 1;

        if section.collapsed {
            continue;
        }

        // PR items
        for item in &section.items {
            let is_selected = row_index == app.list_cursor;

            let status_color = match item.status.as_str() {
                "APPROVED" => Color::Green,
                "CHANGES_REQUESTED" => Color::Red,
                _ => Color::Yellow,
            };

            let line = if is_selected {
                Line::from(vec![
                    Span::styled("  ", Style::default().bg(Color::DarkGray)),
                    Span::styled(
                        format!("#{} ", item.number),
                        Style::default()
                            .fg(Color::White)
                            .bg(Color::DarkGray)
                            .add_modifier(Modifier::BOLD),
                    ),
                    Span::styled(
                        &item.title,
                        Style::default().fg(Color::White).bg(Color::DarkGray),
                    ),
                    Span::styled(
                        format!("  @{}", item.author),
                        Style::default().fg(Color::Gray).bg(Color::DarkGray),
                    ),
                    Span::styled(
                        format!("  {}/{}", item.owner, item.repo),
                        Style::default().fg(Color::Gray).bg(Color::DarkGray),
                    ),
                ])
            } else {
                Line::from(vec![
                    Span::raw("  "),
                    Span::styled(
                        format!("#{} ", item.number),
                        Style::default()
                            .fg(status_color)
                            .add_modifier(Modifier::BOLD),
                    ),
                    Span::styled(&item.title, Style::default().fg(Color::White)),
                    Span::styled(
                        format!("  @{}", item.author),
                        Style::default().fg(Color::DarkGray),
                    ),
                    Span::styled(
                        format!("  {}/{}", item.owner, item.repo),
                        Style::default().fg(Color::DarkGray),
                    ),
                ])
            };

            items.push(ListItem::new(line));
            row_index += 1;
        }
    }

    if items.is_empty() {
        let empty = Paragraph::new(" No reviews found. Press 'r' to refresh.")
            .style(Style::default().fg(Color::Gray))
            .block(Block::default().borders(Borders::ALL).title(" Reviews "));
        f.render_widget(empty, area);
        return;
    }

    let list = List::new(items)
        .block(Block::default().borders(Borders::ALL).title(" Reviews "))
        .highlight_style(ratatui::style::Style::default());
    f.render_stateful_widget(list, area, &mut app.list_state);
}

fn draw_pr_detail(f: &mut Frame, area: Rect, app: &mut App) {
    // Split into metadata panel and content panel
    let chunks = Layout::default()
        .direction(Direction::Vertical)
        .constraints([Constraint::Length(metadata_height(app)), Constraint::Min(1)])
        .split(area);

    draw_pr_metadata(f, chunks[0], app);
    draw_pr_content(f, chunks[1], app);
}

fn metadata_height(app: &mut App) -> u16 {
    if app.pr_metadata.is_some() {
        10
    } else {
        3
    }
}

fn draw_pr_metadata(f: &mut Frame, area: Rect, app: &mut App) {
    let meta = match &app.pr_metadata {
        Some(m) => m,
        None => {
            let p = Paragraph::new(" No metadata available")
                .block(Block::default().borders(Borders::ALL).title(" PR "));
            f.render_widget(p, area);
            return;
        }
    };

    let state_color = match meta.state.as_str() {
        "open" => Color::Green,
        "closed" => Color::Red,
        "merged" => Color::Magenta,
        _ => Color::White,
    };

    let mut lines = vec![
        Line::from(vec![
            Span::styled(
                format!(" #{} ", meta.number),
                Style::default()
                    .fg(Color::Cyan)
                    .add_modifier(Modifier::BOLD),
            ),
            Span::styled(
                &meta.title,
                Style::default()
                    .fg(Color::White)
                    .add_modifier(Modifier::BOLD),
            ),
        ]),
        Line::from(vec![
            Span::raw("  State: "),
            Span::styled(
                &meta.state,
                Style::default()
                    .fg(state_color)
                    .add_modifier(Modifier::BOLD),
            ),
            Span::raw(if meta.draft { " [DRAFT]" } else { "" }),
            Span::raw("  Author: "),
            Span::styled(&meta.author, Style::default().fg(Color::Yellow)),
        ]),
        Line::from(vec![
            Span::raw("  Branch: "),
            Span::styled(&meta.head_ref, Style::default().fg(Color::Green)),
            Span::raw(" → "),
            Span::styled(&meta.base_ref, Style::default().fg(Color::Red)),
        ]),
    ];

    if !meta.ci_status.is_empty() {
        let ci_color = if meta.ci_status.contains("success") || meta.ci_status.contains("passing") {
            Color::Green
        } else if meta.ci_status.contains("fail") {
            Color::Red
        } else {
            Color::Yellow
        };
        lines.push(Line::from(vec![
            Span::raw("  CI: "),
            Span::styled(&meta.ci_status, Style::default().fg(ci_color)),
        ]));
    }

    if !meta.approved_by.is_empty() {
        lines.push(Line::from(vec![
            Span::raw("  Approved by: "),
            Span::styled(
                meta.approved_by.join(", "),
                Style::default().fg(Color::Green),
            ),
        ]));
    }

    if !meta.changes_requested_by.is_empty() {
        lines.push(Line::from(vec![
            Span::raw("  Changes requested by: "),
            Span::styled(
                meta.changes_requested_by.join(", "),
                Style::default().fg(Color::Red),
            ),
        ]));
    }

    if !meta.labels.is_empty() {
        lines.push(Line::from(vec![
            Span::raw("  Labels: "),
            Span::styled(meta.labels.join(", "), Style::default().fg(Color::Magenta)),
        ]));
    }

    if !meta.reviewers.is_empty() {
        lines.push(Line::from(vec![
            Span::raw("  Reviewers: "),
            Span::styled(meta.reviewers.join(", "), Style::default().fg(Color::Cyan)),
        ]));
    }

    let paragraph =
        Paragraph::new(lines).block(Block::default().borders(Borders::ALL).title(" PR Details "));
    f.render_widget(paragraph, area);
}

/// How many lines a hunk has on each side, going by its header,
/// `@@ -start,old +start,new @@`. A side that gives no length has one line.
fn hunk_lengths(header: &str) -> Option<(usize, usize)> {
    let length = |range: &str| match range.split_once(',') {
        Some((_, length)) => length.parse().ok(),
        None => Some(1),
    };
    let mut ranges = header.strip_prefix("@@ -")?.split(' ');
    let old = length(ranges.next()?)?;
    let new = length(ranges.next()?.strip_prefix('+')?)?;
    Some((old, new))
}

/// The lines of a PR's text, those of its diff coloured.
///
/// A changed line can read like a file's header: removing the SQL comment
/// `-- a/b` gives `--- a/b`, and adding `++ b/c` gives `+++ b/c`. So each
/// hunk's lines are counted off its header, and while it still has some to
/// come on a side, a `-` or `+` line is one of them.
fn content_lines(content: &str) -> Vec<Line<'_>> {
    let (mut old_left, mut new_left) = (0, 0);
    content
        .lines()
        .map(|line| {
            let added = line.starts_with('+') && (new_left > 0 || !line.starts_with("+++"));
            let removed = line.starts_with('-') && (old_left > 0 || !line.starts_with("---"));
            if line.starts_with("@@") {
                (old_left, new_left) = hunk_lengths(line).unwrap_or((0, 0));
            } else if line.starts_with("diff ") {
                (old_left, new_left) = (0, 0);
            } else {
                let unchanged = line.starts_with(' ');
                old_left = old_left.saturating_sub(usize::from(removed || unchanged));
                new_left = new_left.saturating_sub(usize::from(added || unchanged));
            }

            let style = if added {
                Style::default().fg(Color::Green)
            } else if removed {
                Style::default().fg(Color::Red)
            } else if line.starts_with("@@") {
                Style::default().fg(Color::Cyan)
            } else if line.starts_with("diff ") || line.starts_with("index ") {
                Style::default().fg(Color::Yellow)
            } else if line.starts_with("┌─") || line.starts_with("│") || line.starts_with("└─")
            {
                Style::default().fg(Color::Magenta)
            } else {
                Style::default()
            };
            Line::from(Span::styled(line, style))
        })
        .collect()
}

fn draw_pr_content(f: &mut Frame, area: Rect, app: &mut App) {
    let paragraph = Paragraph::new(content_lines(&app.pr_content))
        .block(Block::default().borders(Borders::ALL).title(" Content "))
        .wrap(Wrap { trim: false })
        .scroll((app.pr_scroll, 0));
    f.render_widget(paragraph, area);
}

fn draw_plugin_selector(f: &mut Frame, area: Rect, app: &mut App) {
    if app.plugins.is_empty() {
        let empty = Paragraph::new(" No plugins configured.")
            .style(Style::default().fg(Color::Gray))
            .block(
                Block::default()
                    .borders(Borders::ALL)
                    .title(" Select Plugin "),
            );
        f.render_widget(empty, area);
        return;
    }

    let items: Vec<ListItem> = app
        .plugins
        .iter()
        .enumerate()
        .map(|(i, name)| {
            let style = if i == app.plugin_cursor {
                Style::default()
                    .fg(Color::White)
                    .bg(Color::Blue)
                    .add_modifier(Modifier::BOLD)
            } else {
                Style::default().fg(Color::Cyan)
            };
            ListItem::new(Line::from(Span::styled(format!("  {}", name), style)))
        })
        .collect();

    let mut list_state = ListState::default();
    list_state.select(Some(app.plugin_cursor));

    let list = List::new(items).block(
        Block::default()
            .borders(Borders::ALL)
            .title(" Select Plugin "),
    );
    f.render_stateful_widget(list, area, &mut list_state);
}

fn draw_plugin_output(f: &mut Frame, area: Rect, app: &mut App) {
    let title = match &app.active_plugin {
        Some(name) => format!(" Plugin: {} ", name),
        None => " Plugin Output (all) ".to_string(),
    };

    let lines: Vec<Line> = app
        .plugin_content
        .lines()
        .map(|line| {
            let style = if line.starts_with("## ") || line.starts_with("# ") {
                Style::default()
                    .fg(Color::Cyan)
                    .add_modifier(Modifier::BOLD)
            } else if line.starts_with("Status: success") {
                Style::default().fg(Color::Green)
            } else if line.starts_with("Status: error") {
                Style::default().fg(Color::Red)
            } else if line.starts_with("Status: pending") {
                Style::default().fg(Color::Yellow)
            } else {
                Style::default()
            };
            Line::from(Span::styled(line, style))
        })
        .collect();

    let paragraph = Paragraph::new(lines)
        .block(Block::default().borders(Borders::ALL).title(title))
        .wrap(Wrap { trim: false })
        .scroll((app.plugin_scroll, 0));
    f.render_widget(paragraph, area);
}

#[cfg(test)]
mod tests {
    use super::*;

    /// The colour of each line of `content`, beside it.
    fn colours(content: &str) -> Vec<(&str, Option<Color>)> {
        content
            .lines()
            .zip(content_lines(content))
            .map(|(text, line)| (text, line.spans[0].style.fg))
            .collect()
    }

    const ADDED: Option<Color> = Some(Color::Green);
    const REMOVED: Option<Color> = Some(Color::Red);
    const HUNK: Option<Color> = Some(Color::Cyan);
    const HEADER: Option<Color> = Some(Color::Yellow);

    /// Removing `-- x` gives a line that starts with `---`, and adding `++ x`
    /// one that starts with `+++`, as the lines of a file's header do.
    #[test]
    fn test_changed_lines_that_look_like_headers_are_coloured() {
        let expected = vec![
            ("diff --git a/a.sql b/a.sql", HEADER),
            ("index 1111111..2222222 100644", HEADER),
            ("--- a/a.sql", None),
            ("+++ b/a.sql", None),
            ("", None),
            ("@@ -1,4 +1,3 @@ first", HUNK),
            ("--- a/old.sql", REMOVED),
            ("+++ b/README.md", ADDED),
            (" same", None),
            ("----", REMOVED),
            ("---", REMOVED),
            ("+++x;", ADDED),
            ("", None),
            ("@@ -9 +8 @@", HUNK),
            ("--- one line", REMOVED),
            ("\\ No newline at end of file", None),
            ("+++ on each side", ADDED),
            ("diff --git a/b.sql b/b.sql", HEADER),
            ("--- a/b.sql", None),
            ("+++ b/b.sql", None),
            ("", None),
            ("@@ -0,0 +1,2 @@", HUNK),
            ("+++ b/a.sql", ADDED),
            ("+last", ADDED),
        ];
        let content: Vec<&str> = expected.iter().map(|(text, _)| *text).collect();
        assert_eq!(colours(&content.join("\n")), expected);
    }

    /// A hunk ends where its header says, or with its file. Past its lines, a
    /// changed one is coloured unless it looks like a header.
    #[test]
    fn test_lines_past_a_hunk_are_not_its_own() {
        let expected = vec![
            ("--- a/a.sql", None),
            ("+++ b/a.sql", None),
            ("@@ -1,2 +1,2 @@", HUNK),
            (" same", None),
            ("--- old", REMOVED),
            ("+++ new", ADDED),
            ("--- a/b.sql", None),
            ("+++ b/b.sql", None),
            ("@@ -1 +1 @@", HUNK),
            ("--- old", REMOVED),
            ("+++ new", ADDED),
            ("-more", REMOVED),
            ("+more", ADDED),
            ("--- a/c.sql", None),
            ("+++ b/c.sql", None),
            ("@@ -1,9 +1,9 @@", HUNK),
            ("-short", REMOVED),
            ("diff --git a/d.sql b/d.sql", HEADER),
            ("--- a/d.sql", None),
            ("+++ b/d.sql", None),
        ];
        let content: Vec<&str> = expected.iter().map(|(text, _)| *text).collect();
        assert_eq!(colours(&content.join("\n")), expected);
    }
}
