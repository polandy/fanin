'use strict';
// Makes the deliberately broken copy of mockup.html: the reserved places are taken away (the rate field of a USD period
// included), a button row is too tight, a field is too low and a row is too wide. check.js must FAIL on it in every one of these groups.
// Usage: node break.js <mockup.html> <mockup-broken.html>
const fs = require('fs');
let s = fs.readFileSync(process.argv[2], 'utf8');
const swap = (a, b) => { if (!s.includes(a)) { console.error('anchor not found: ' + a); process.exit(2); } s = s.split(a).join(b); };
swap('.msg.short{min-height:44px}', '.msg.short{min-height:0}');                       // the hint slot grows with its text
swap('.pstate{min-height:104px;', '.pstate{min-height:0;');                             // the line about the plan grows with its text
swap('.cmp{min-height:57px;', '.cmp{min-height:0;');                                   // so does the line about prices
swap('min-height:62px;padding-top:6px;font-size:var(--fs-sec)}', 'padding-top:6px;font-size:var(--fs-sec)}'); // a row is as high as its figures
swap('#notice{z-index:40}', '#notice{z-index:40;position:static;margin-top:12px}');   // the line for no connection takes a place in the page
swap('.pv{border:1px solid var(--line);border-radius:var(--r-2);padding:10px 12px;min-height:190px;', '.pv{border:1px solid var(--line);border-radius:var(--r-2);padding:10px 12px;');
swap(' .pv{min-height:172px}', ' .pv{min-height:0}');                                  // "What changes" grows with the verdict
swap('.acts{display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1fr);gap:var(--target-gap);margin-top:var(--sp-1)}', '.acts{display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1fr);gap:4px;margin-top:0}'); // 4 px between buttons
swap('height:var(--target);border:1px solid var(--line-strong);border-radius:var(--r-2);padding:8px 10px;background:var(--card);font-size:16px}', 'height:36px;border:1px solid var(--line-strong);border-radius:var(--r-2);padding:8px 10px;background:var(--card);font-size:16px}'); // a 36 px field
swap('.f.rate-f[data-off]{visibility:visible}', '.f.rate-f[data-off]{display:none}');   // the rate field has no place for USD: CHF moves the name
swap('.rowp .btn{min-width:84px}', '.rowp .btn{min-width:84px}.rowp .d{white-space:nowrap;min-width:420px}'); // a row wider than a phone
fs.writeFileSync(process.argv[3], s); console.log('broken copy written');
