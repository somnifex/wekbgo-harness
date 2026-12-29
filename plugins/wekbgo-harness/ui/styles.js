    // 与 frontend/public/brand/theme.css 和 resource-card.less 同步，样式只作用于插件。
    const css = `
      .wk-app{--app-page: #f4f7f6;--app-surface: #fff;--app-brand-ink: #1f3633;--app-brand-gold: #c2a378;--app-brand: #2f6259;--app-on-brand: #fff;--app-selection: #e5efec;--app-body: #263b37;--app-subtle: #526d68;--app-divider: #dce6e2;color:var(--app-body);background:var(--app-surface);font:14px/1.55 system-ui,sans-serif;letter-spacing:0;overflow-wrap:anywhere;min-width:0;container-type:inline-size}
      :is([data-ds-theme=dark],[data-theme=dark],[data-ds-color-scheme=dark],.dark) .wk-app{--app-page: #111c1a;--app-surface: #1b2927;--app-brand-ink: #dcefe9;--app-brand-gold: #d6b88c;--app-brand: #9ccfc1;--app-on-brand: #152320;--app-selection: #263f39;--app-body: #d4e3df;--app-subtle: #a0beb6;--app-divider: #344c46;color-scheme:dark}
      @media(prefers-color-scheme:dark){html:not([data-ds-theme=light]):not([data-theme=light]) .wk-app{--app-page: #111c1a;--app-surface: #1b2927;--app-brand-ink: #dcefe9;--app-brand-gold: #d6b88c;--app-brand: #9ccfc1;--app-on-brand: #152320;--app-selection: #263f39;--app-body: #d4e3df;--app-subtle: #a0beb6;--app-divider: #344c46;color-scheme:dark}}
      .wk-app *,.wk-app{box-sizing:border-box}
      .wk-browser{display:flex;align-items:flex-start;gap:16px;min-width:0}
      .wk-browser>.kb-results{min-width:0;flex:1;overflow:visible}
      .wk-tree{width:clamp(156px,23%,260px);display:grid;gap:3px;max-height:62vh;overflow:auto}
      .wk-app .wk-tree button{display:flex;align-items:center;gap:6px;justify-content:start;text-align:left;border:0;min-width:0}
      .wk-tree>div{display:flex;min-width:0}.wk-tree>div>button:last-child{flex:1}.wk-app .wk-tree button[aria-expanded]{padding:3px}
      .wk-tree span{overflow:hidden;text-overflow:ellipsis;white-space:nowrap;flex:1}
      .wk-tree button[aria-pressed=true]{background:var(--app-divider);color:var(--app-brand)}
      .wk-row-actions{display:flex;align-items:center;gap:4px;position:relative}
      .wk-row-actions summary,.wk-options summary{cursor:pointer;padding:7px;list-style:none}
      .wk-row-actions .wk-menu{right:0;min-width:160px;z-index:8}
      .wk-app .wk-row-actions .kb-actions,.wk-options[open]{display:grid;gap:4px}
      .wk-options[open]{max-height:180px;overflow:auto}
      .wk-editor textarea{width:100%;resize:vertical;font:inherit;min-height:180px}
      @media(max-width:760px){.wk-browser{display:block}.wk-tree{display:flex;width:100%;overflow:auto}.wk-tree>div{flex-shrink:0}.wk-row-actions{flex-direction:column}.wk-filter .wk-segments{flex-wrap:wrap}}
      .wk-app [hidden]{display:none!important}
      .wk-panel{width:100%;height:100%;flex:1;min-height:0;overflow:auto}
      .wk-content{padding:20px 28px 36px}
      .wk-content:has(.wk-card .wk-menu){padding-bottom:112px}
      .wk-app.wk-chat{container-type:normal;display:inline-flex;background:transparent;flex:none}
      .wk-chat .wk-trigger{border:0;background:transparent;min-height:28px;padding:4px 6px;color:var(--app-subtle)}
      .wk-trigger span{max-width:90px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
      .wk-chat button[aria-pressed=true]{color:var(--app-brand);background:var(--app-selection)}
      .wk-app.wk-chat dialog{width:min(480px,94%)}
      .wk-list{display:grid;grid-template-columns:minmax(0,1fr);gap:10px;padding-top:14px}
      .wk-list label{display:flex;gap:10px;align-items:center;cursor:pointer;padding:6px;border-radius:6px}
      .wk-list label:hover{background:var(--app-page)}
      .wk-list label span{min-width:0;overflow-wrap:anywhere}
      .wk-list small{display:block;font-size:12px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;direction:rtl;text-align:left}
      @media(max-width:760px){.wk-trigger span{display:none}}
      .wk-app :is(h1,h2,h3,strong,.wk-tools,.wk-bar,.wk-crumb,.kb-actions,footer,.wk-segments,.wk-search,.wk-link small){display:flex;align-items:center;gap:8px;min-width:0}
      .wk-app :is(h1,h2,h3){font-weight:600;font-size:18px;line-height:1.35;margin:0;color:var(--app-brand-ink)}
      .wk-app h1{font-size:24px}
      .wk-app svg{flex:none}
      .wk-app .wk-bar{justify-content:space-between;flex-wrap:wrap}
      .wk-app .wk-tools,.wk-app .kb-actions,.wk-app footer,.wk-app .wk-segments{flex-wrap:wrap}
      .wk-app :is(small,.wk-group,.wk-summary,.wk-muted,output){color:var(--app-subtle);font-size:13px}
      .wk-app :is(button,input,select,textarea){font:inherit;font-size:13px;color:inherit;min-width:0;max-width:100%;min-height:32px;padding:5px 10px;border:1px solid var(--app-divider);border-radius:6px;background:var(--app-surface)}
      .wk-app button{display:inline-flex;align-items:center;justify-content:center;gap:6px;cursor:pointer;line-height:1.45}
      .wk-app button:disabled{opacity:.6;cursor:default}
      .wk-app button:enabled:hover{background:var(--app-page);border-color:var(--app-subtle)}
      .wk-app :focus-visible{outline:2px solid var(--app-brand);outline-offset:1px}
      .wk-app button:is(.wk-primary,[type=submit]){background:var(--app-brand);color:var(--app-on-brand);border-color:transparent}
      .wk-app button:is(.wk-primary,[type=submit]):enabled:hover{background:var(--app-brand-ink)}
      .wk-app .wk-primary:focus-visible{outline-offset:3px}
      .wk-app :is(.wk-icon,.wk-group,.wk-crumb button,nav button){background:transparent;border:0;padding:4px}
      .wk-app .wk-icon{width:32px;height:32px;color:var(--app-subtle)}
      .wk-app :is(.wk-icon,nav button)[aria-pressed=true]{background:var(--app-selection);color:var(--app-brand)}
      .wk-filter{margin:16px 0 12px;border-bottom:1px solid var(--app-divider);padding-bottom:12px}
      .wk-app .wk-segments{padding:3px;background:var(--app-page);border-radius:8px;gap:2px}
      .wk-app .wk-segments button{background:transparent;border:0;min-height:26px;padding:3px 10px;color:var(--app-subtle)}
      .wk-app .wk-segments button[aria-pressed=true]{background:var(--app-surface);color:var(--app-brand);box-shadow:0 1px 3px #121e1b20}
      .wk-app .wk-segments small{font-size:12px}
      .wk-app .wk-search{position:relative;width:min(260px,100%)}
      .wk-search svg{position:absolute;left:10px;color:var(--app-subtle)}
      .wk-app .wk-search input{width:100%;padding-left:32px;border-color:var(--app-subtle)}
      .wk-app .wk-group{padding-inline:3px;margin-bottom:4px}
      .wk-app section+section{margin-top:16px}
      .wk-grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(min(100%,260px),1fr));gap:16px}
      .wk-card{position:relative;min-width:0}
      .wk-app .wk-link{display:flex;flex-direction:column;align-items:stretch;gap:6px;width:100%;min-height:146px;height:100%;border-radius:10px;text-align:left;padding:16px}
      .wk-app .wk-link:enabled:hover{background:var(--app-surface);box-shadow:0 3px 10px #172a240d}
      .wk-card strong{min-height:28px;padding-right:62px;font-size:15px}
      .wk-card strong span{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
      .wk-summary,.wk-panel .kb-row button:not(.kb-source)>span{display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden;line-height:20px}
      .wk-link small{margin-top:auto;flex-wrap:wrap}
      .wk-link time{margin-left:auto;font-size:12px}
      .wk-app .wk-card .wk-tools{position:absolute;top:16px;right:12px;gap:0}
      .wk-card button.wk-icon{width:28px;min-height:28px;height:28px}
      .wk-empty{display:grid;justify-items:center;gap:12px;padding:48px 0}
      .wk-app dialog{width:min(840px,94%);max-height:90dvh;overflow:auto;padding:20px;margin:auto;border:1px solid var(--app-divider);border-radius:8px;background:var(--app-surface);color:inherit;box-shadow:0 12px 48px #0002}
      .wk-app dialog::backdrop{background:#08141055}
      .wk-app dialog:has(.wk-editor){width:min(480px,94%)}
      .wk-app dialog header{padding-bottom:12px;border-bottom:1px solid var(--app-divider)}
      .wk-editor{display:grid;gap:12px;margin-top:16px}
      .wk-editor label{display:grid;gap:6px}
      .wk-editor textarea{resize:vertical}
      .wk-editor>button{justify-self:start}
      .wk-app footer{justify-content:flex-end;gap:10px;padding:14px 0 0;border-top:1px solid var(--app-divider)}
      .wk-app footer span{margin-right:auto;font-size:13px;color:var(--app-subtle)}
      .wk-app [role=alert]{color:light-dark(#a52c24,#ffaca1)}
      .wk-app .kb-actions{margin:12px 0}
      .wk-app .kb-actions input:not([type=checkbox]){flex:1 1 150px}
      .wk-app input[type=checkbox]{width:16px;height:16px;min-height:16px;accent-color:var(--app-brand);flex:none}
      .wk-app .kb-row{display:flex;align-items:center;gap:8px;min-width:0;border-bottom:1px solid var(--app-divider)}
      .wk-app .kb-row button:not(.kb-source){display:grid;flex:1;justify-content:stretch;text-align:left;padding:12px 8px;gap:4px;border:0;overflow-wrap:anywhere;font-size:14px}
      .wk-app .wk-grid .kb-row{border:1px solid var(--app-divider);border-radius:8px;padding:4px;align-items:stretch;flex-wrap:wrap}
      .wk-app .kb-row .wk-row-actions button:not(.kb-source){padding:6px;font-size:12px;white-space:nowrap}
      .wk-app .kb-row strong{font-size:14px}
      .wk-app .kb-row small{font-size:12px}
      .wk-app .kb-results{margin:10px 0}
      .wk-app label.kb-row{display:flex;cursor:pointer;padding:12px 4px}
      .wk-app .kb-job{line-height:1.8;margin:16px 0}
      .wk-app .wk-more{position:relative;display:flex;align-items:center}
      .wk-app .wk-menu{position:absolute;right:0;top:calc(100% + 4px);z-index:8;background:var(--app-surface);padding:4px;border:1px solid var(--app-divider);box-shadow:0 5px 18px #102c261a;border-radius:8px;width:148px}
      .wk-app .wk-menu button{width:100%;justify-content:flex-start;gap:10px;border:0;min-height:34px}
      .wk-app .wk-danger,.wk-app .failed,.wk-app .interrupted{color:light-dark(#b22c26,#ffaca1)}
      .wk-app button.wk-destructive{background:#af3029;color:white;border-color:transparent}
      .wk-app button.wk-destructive:enabled:hover{background:#912821}
      .wk-catalog{margin:4px 0 14px}
      .wk-catalog>span{display:block;padding:16px 0}
      .wk-library{display:grid;align-items:center;grid-template-columns:auto minmax(0,1fr) auto auto;gap:10px;padding:12px 0;border-bottom:1px solid var(--app-divider)}
      .wk-library.wk-task{grid-template-columns:minmax(0,1fr) auto}.wk-task>div{min-width:0}
      .wk-library>svg,.wk-card strong>svg,.wk-import-head svg{color:var(--app-brand)}
      .wk-library small,.wk-progress .wk-tools small,.wk-import-list li span:first-child{display:block;overflow:hidden;white-space:nowrap;text-overflow:ellipsis}
      .wk-dock{display:grid;gap:6px;margin-bottom:12px}
      .wk-app .wk-progress{padding:5px 10px;border:1px solid var(--app-divider);border-radius:10px;background:var(--app-page)}
      .wk-app .wk-progress .wk-bar{justify-content:flex-start;gap:8px;font-size:13px}
      .wk-progress .wk-bar>small{max-width:14em;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
      .wk-progress [role=status]{margin-right:auto;color:var(--app-brand-ink)}
      .wk-app .wk-progress h3 button{background:transparent;color:var(--app-brand);font-weight:600;border:0;padding-inline:4px}
      .wk-app .wk-progress progress{width:86px;margin:0}
      .wk-app .wk-import .wk-segments{flex-wrap:wrap;max-width:100%}
      .wk-app .wk-menu.wk-above{top:auto;bottom:calc(100% + 4px)}
      .wk-app .wk-row-actions .wk-menu{right:38px;max-height:min(50dvh,310px);overflow:auto}
      .wk-row-actions>details>summary{display:grid;place-items:center;min-width:34px;min-height:34px;border-radius:6px}
      .wk-row-actions>details[open]>summary{background:var(--app-selection)}
      .wk-app .wk-preview{width:min(600px,94%);padding:20px 24px}
      .wk-import-head{padding-block:16px 6px}
      .wk-import .wk-segments{margin-top:12px;width:fit-content}
      .wk-app .wk-import .wk-segments button{font-size:12px;padding-inline:8px}
      .wk-import-list{list-style:none;margin:10px 0;padding:0;max-height:min(320px,39dvh);overflow:auto;overscroll-behavior:contain}
      .wk-progress .wk-import-list{max-height:min(246px,36dvh)}
      .wk-import-list li{display:grid;grid-template-columns:auto minmax(0,1fr) auto auto;gap:10px;align-items:center;padding:10px 6px;border-bottom:1px solid var(--app-divider);font-size:13px}
      .wk-import-list li:last-child{border:0}
      .wk-import-list svg{color:var(--app-subtle)}
      .wk-import-list li small{font-size:12px;display:block}
      .wk-import .wk-status{color:var(--app-subtle);font-size:12px}
      .wk-import :is(.done,.running,.uploading){color:var(--app-brand);font-weight:600}
      .wk-import .review{color:light-dark(#966212,#ebbd77)}
      .wk-import .wk-pages{margin:8px 0 14px}
      .wk-import .wk-pages button{border:0;color:var(--app-brand);padding-inline:4px}
      .wk-import .wk-recipient{font-size:13px;margin-bottom:6px}
      .wk-import>small{display:block;margin-bottom:10px}
      .wk-import progress{display:block;margin:10px 0}
      @media(max-width:640px){.wk-app .wk-import .wk-segments button{padding-inline:5px}.wk-import-list li{gap:6px;padding-inline:0}}
      .wk-app progress{width:100%;height:6px;accent-color:var(--app-brand)}
      .wk-app .wk-reader pre{font:inherit;white-space:pre-wrap;line-height:1.85;max-width:75ch;margin:16px auto;overflow-wrap:anywhere}
      .wk-reader h3{margin:16px 0}
      .wk-app .wk-capabilities{display:grid;gap:10px;padding:12px 0;overflow-wrap:anywhere}
      .wk-app .wk-capabilities .wk-bar{justify-content:space-between;flex-wrap:wrap}
      .wk-app .wk-scope-summary{display:grid;gap:5px;margin:8px 0 14px;padding:10px 14px;background:var(--app-page);border-left:3px solid var(--app-brand-ink);border-radius:5px;overflow-wrap:anywhere}
      .wk-app .wk-scope-summary small,.wk-app .wk-setting-source small{color:var(--app-subtle)}
      .wk-app .wk-setting-source{display:flex;justify-content:flex-end;gap:10px;align-items:center;flex-wrap:wrap;font-size:12px}
      .wk-app .wk-setting-source button{font-size:12px;padding:3px 7px}
      .wekbgo-settings details{margin:10px 0}.wekbgo-settings summary{cursor:pointer;color:var(--app-brand-ink);padding:6px 0}
      .wk-app .wk-recognition-info{line-height:1.6;padding:12px;border:1px solid var(--app-divider);border-radius:8px;margin:6px 0 12px}
      .wekbgo-settings{width:100%;max-width:800px;padding:8px 4px 16px}
      .wekbgo-settings input:not([type=checkbox]),.wekbgo-settings select{width:100%;min-height:36px}
      .wekbgo-settings .wk-url-format{display:block;overflow-wrap:anywhere;margin-bottom:6px}
      @container (width>=460px){.wekbgo-settings .wk-url-format{margin-left:calc(35% + 10px)}}
      .wekbgo-settings fieldset{min-width:0;border:0;padding:18px 0;margin:0;border-top:1px solid var(--app-divider)}
      .wekbgo-settings legend{font-weight:600;font-size:16px;padding-right:12px;color:var(--app-brand-ink)}
      .wekbgo-settings fieldset label:not(.kb-row){display:grid;grid-template-columns:minmax(130px,35%) minmax(0,1fr);gap:10px;align-items:center;padding:6px 0}
      .wekbgo-settings:not(.wk-standalone) :is(.kb-results,pre){max-height:340px;overflow:auto}
      .wk-standalone{display:grid;grid-template-columns:156px minmax(0,1fr);gap:16px;padding:16px 0 0}
      .wk-standalone fieldset{min-height:290px;border:0;padding:10px 0}
      .wk-standalone nav{background:var(--app-page);border-radius:6px;padding:8px}
      .wk-standalone nav button{width:100%;justify-content:flex-start;min-height:38px;padding-inline:12px;font-size:14px}
      .wk-standalone footer{grid-column:1/-1}
      @container (width<660px){.wk-content{padding:16px}.wk-standalone{display:block}.wk-standalone nav{display:flex;flex-wrap:wrap;margin-bottom:12px}.wk-standalone nav button{width:auto}.wk-app .wk-search{width:100%}}
      @container (width<460px){.wekbgo-settings fieldset label:not(.kb-row){grid-template-columns:minmax(0,1fr)}.wk-app .wk-segments button{padding:4px 6px}.wk-app input:not([type=checkbox]){font-size:16px}.wk-app dialog{padding:14px}.wk-app .wk-tools{gap:4px}}
      .wk-app :is(.wk-counts,.kb-actions){display:flex;gap:8px;align-items:center;flex-wrap:wrap}
      .wk-app .kb-actions>.kb-actions{margin:0}
      .wk-app .kb-manager button{min-height:34px}
      .wk-app :focus-visible{outline:2px solid var(--app-brand);outline-offset:2px}
      .wk-app :is(.wk-bin,.wk-prompt,.wk-review-summary,.wk-history){display:grid;gap:10px;padding:16px;border:1px solid var(--app-divider);border-radius:12px;margin-block:12px;background:var(--app-page);grid-template-columns:minmax(0,1fr)}
      .wk-counts strong,.wk-review-summary h3{color:var(--app-brand-ink)}
      .wk-counts span{color:var(--app-subtle)}
      .wk-history>button{display:flex;justify-content:space-between;gap:8px;text-align:left}
      .wk-history small{flex:none}
      .wk-app .wk-review-summary{grid-template-columns:minmax(0,1fr) auto;align-items:center;padding:12px 16px;gap:6px 12px}
      .wk-review-summary>.kb-actions{grid-column:2;grid-row:1/3;margin:0}
      .wk-review-summary>:is(label,details,small){grid-column:1/-1}
      .wk-review-summary summary,.kb-job summary,.wk-suspects summary{cursor:pointer;color:var(--app-brand);padding:6px 0}
      .wk-app .wk-reader{min-width:0;container-type:inline-size}
      .wk-reader header strong{flex:1 1 10em;min-width:0}.wk-app .wk-reader :is(.wk-bar,.kb-actions,aside,pre,.wk-turn label){min-width:0;max-width:100%;overflow-wrap:anywhere}.wk-app .wk-reader .wk-bar{flex-wrap:wrap}.wk-reader .wk-turn select{width:auto}
      .wk-app .wk-compare{display:grid;grid-template-columns:minmax(0,1fr) clamp(260px,31%,400px);gap:16px;align-items:start}
      .wk-compare aside,.wk-scan{min-width:0;overflow:auto;max-height:72dvh;padding:14px;background:var(--app-page);border-radius:10px;overscroll-behavior:contain}
      .wk-scan{height:clamp(260px,72dvh,1100px);position:relative;padding:0 12px}.wk-scan-short{height:auto;max-height:none}
      .wk-scan figure{display:grid;place-items:center;aspect-ratio: .76;margin:12px auto;background:white;color:#405953;box-shadow:0 1px 5px #102c2626}
      .wk-scan img{display:block;width:100%;height:auto}
      .wk-bin img{max-width:100%;height:auto}
      .wk-bin pre{white-space:pre-wrap;max-height:40vh;overflow:auto}
      .wk-app .wk-turn{margin:8px 0;gap:6px}
      .wk-app .wk-turn input[type=number]{width:5.5em;flex:none}
      .wk-suspects{margin-top:12px}
      .wk-suspects details{font-size:13px}
      .wk-bin input,.wk-app .kb-manager select{max-width:100%;min-width:0}
      @container (width<780px){.wk-app .wk-compare{grid-template-columns:minmax(0,1fr)}.wk-compare .wk-scan{height:54dvh}.wk-compare .wk-scan-short{height:auto;max-height:none}.wk-compare aside{max-height:none}.wk-compare aside .kb-actions{margin:6px 0}}
      @container (width<660px){.wk-app .kb-manager button,.wk-row-actions>details>summary{min-height:44px}.wk-app .wk-review-summary{grid-template-columns:minmax(0,1fr);padding:12px}.wk-review-summary>.kb-actions{grid-area:auto}.wk-app .wk-row-actions{max-width:42%}.wk-app .wk-row-actions .wk-menu{right:0}.wk-app .wk-turn button{padding-inline:8px}.wk-app .wk-history>button{flex-wrap:wrap}}
    `
