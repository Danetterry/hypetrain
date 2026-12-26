<script module>
  import drive_file_move from '@material-symbols/svg-400/rounded/drive_file_move.svg?raw';
  import folder_open from '@material-symbols/svg-400/rounded/folder_open.svg?raw';
  import create_new_folder from '@material-symbols/svg-400/rounded/create_new_folder.svg?raw';
  import folder from '@material-symbols/svg-400/rounded/folder.svg?raw';
  import menu_book from '@material-symbols/svg-400/rounded/menu_book.svg?raw';
  import star from '@material-symbols/svg-400/rounded/star.svg?raw';
  import star_fill from '@material-symbols/svg-400/rounded/star-fill.svg?raw';
  import interests from '@material-symbols/svg-400/rounded/interests.svg?raw';
  import schedule from '@material-symbols/svg-400/rounded/schedule.svg?raw';
  import dashboard from '@material-symbols/svg-400/rounded/dashboard.svg?raw';
  import settings from '@material-symbols/svg-400/rounded/settings.svg?raw';
  import menu from '@material-symbols/svg-400/rounded/menu.svg?raw';
  import search from '@material-symbols/svg-400/rounded/search.svg?raw';
  import play_arrow_fill from '@material-symbols/svg-400/rounded/play_arrow-fill.svg?raw';
  import rss_feed from '@material-symbols/svg-400/rounded/rss_feed.svg?raw';
  import refresh from '@material-symbols/svg-400/rounded/refresh.svg?raw';
  import add from '@material-symbols/svg-400/rounded/add.svg?raw';
  import open_in_new from '@material-symbols/svg-400/rounded/open_in_new.svg?raw';
  import chevron_left from '@material-symbols/svg-400/rounded/chevron_left.svg?raw';
  import warning from '@material-symbols/svg-400/rounded/warning.svg?raw';
  import close from '@material-symbols/svg-400/rounded/close.svg?raw';
  import check from '@material-symbols/svg-400/rounded/check.svg?raw';
  import arrow_upward from '@material-symbols/svg-400/rounded/arrow_upward.svg?raw';
  import arrow_downward from '@material-symbols/svg-400/rounded/arrow_downward.svg?raw';
  import edit from '@material-symbols/svg-400/rounded/edit.svg?raw';
  import trash from '@material-symbols/svg-400/rounded/delete.svg?raw';
  import tune from '@material-symbols/svg-400/rounded/tune.svg?raw';
  import restart_alt from '@material-symbols/svg-400/rounded/restart_alt.svg?raw';
  import remove from '@material-symbols/svg-400/rounded/remove.svg?raw';
  import arrow_back from '@material-symbols/svg-400/rounded/arrow_back.svg?raw';
  import arrow_forward from '@material-symbols/svg-400/rounded/arrow_forward.svg?raw';
  import dark_mode from '@material-symbols/svg-400/rounded/dark_mode.svg?raw';
  import psychology from '@material-symbols/svg-400/rounded/psychology.svg?raw';
  import hub from '@material-symbols/svg-400/rounded/hub.svg?raw';
  import memory from '@material-symbols/svg-400/rounded/memory.svg?raw';

  const symbols = {
    drive_file_move,
    edit,
    folder,
    folder_open,
    create_new_folder,
    menu_book,
    star,
    star_fill,
    interests,
    schedule,
    dashboard,
    settings,
    menu,
    search,
    play_arrow_fill,
    rss_feed,
    refresh,
    add,
    open_in_new,
    chevron_left,
    warning,
    close,
    check,
    arrow_upward,
    arrow_downward,
    delete: trash,
    tune,
    restart_alt,
    remove,
    arrow_back,
    arrow_forward,
    dark_mode,
    psychology,
    hub,
    memory,
  };
</script>

<script>
  let { name, size = 20, ...attrs } = $props();
</script>

<svg width={size} height={size} viewBox="0 -960 960 960" fill="currentColor" aria-hidden="true" {...attrs}>
  {@html symbols[name].replace(/<\/?svg[^>]*>/g, '')}
</svg>
