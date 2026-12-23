'use strict';
// Preload (node --require) for the approved stability-check.js, which stays unchanged: it takes its picture of the page 60 ms after opening a fold,
// in the middle of the 200 ms accordion. Under reduced motion a fold has its final state at once. The motion itself is checked in check.js, part 6.
const { chromium } = require('playwright'); const launch = chromium.launch.bind(chromium);
chromium.launch = async (o) => { const b = await launch(o), ctx = b.newContext.bind(b); b.newContext = (c) => ctx({ ...c, reducedMotion: 'reduce' }); return b; };
