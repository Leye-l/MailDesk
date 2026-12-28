<template>
  <svg
    class="postcard"
    aria-hidden="true"
    focusable="false"
    viewBox="0 0 640 338"
    preserveAspectRatio="xMaxYMax slice"
    fill="none"
    xmlns="http://www.w3.org/2000/svg"
  >
    <defs>
      <linearGradient id="sky" x2="0" y2="1">
        <stop stop-color="#b6e4dc" />
        <stop offset="1" stop-color="#fff5ce" />
      </linearGradient>
      <linearGradient id="fade">
        <stop stop-color="white" stop-opacity="0" />
        <stop offset=".31" stop-color="white" />
      </linearGradient>
      <linearGradient id="sea" x2=".23" y2=".88">
        <stop stop-color="#83cec6" />
        <stop offset="1" stop-color="#bfe7d3" />
      </linearGradient>
      <linearGradient id="surface" x2=".25" y2="1">
        <stop stop-color="#4db49a" />
        <stop offset=".6" stop-color="#137963" />
        <stop offset="1" stop-color="#0d5347" />
      </linearGradient>
      <linearGradient id="envelope" x2="0" y2=".86">
        <stop stop-color="#fffcf2" />
        <stop offset="1" stop-color="#ffe4b2" />
      </linearGradient>
      <linearGradient id="sand" x2=".55" y2=".54">
        <stop stop-color="#dbeabc" />
        <stop offset="1" stop-color="#85c39d" />
      </linearGradient>
      <mask id="cut"><path fill="url(#fade)" d="M0 0h640v338H0z" /></mask>
      <g id="cypress">
        <path d="M0 0v-58" stroke="#226b5c" stroke-width="3" />
        <path d="M0-94C-10-85-21-19 0-19S10-85 0-94" fill="currentColor" />
        <path d="M0-94V-19C17-17 11-71 0-94" fill="#072e26" opacity=".16" />
      </g>
      <g id="wing">
        <path d="M-9-3q7 0 9 5 5-7 12-6" stroke="#245f56" stroke-width="2.1" stroke-linecap="round" />
      </g>
      <path id="cloud" d="M0 0Q7-11 20-9C28-28 55-32 64-9Q88-18 96 0Z" fill="#fffcf3" />
    </defs>
    <g mask="url(#cut)">
      <path fill="url(#sky)" d="M0 0h640v338H0z" />
      <circle cx="460" cy="114" r="77" fill="#fff5c3" opacity=".22" />
      <circle cx="460" cy="114" r="59" fill="#ffda91" />
      <g opacity=".84" class="clouds">
        <use href="#cloud" transform="translate(118 123) scale(.8)" />
        <use href="#cloud" transform="translate(243 63) scale(.58)" />
        <use href="#cloud" transform="translate(474 95) scale(1.05)" />
        <use href="#cloud" transform="translate(395 130) scale(.65)" />
        <use href="#cloud" transform="translate(551 63) scale(.55)" />
      </g>
      <g>
        <use href="#wing" transform="translate(354 67) rotate(-8)" />
        <use href="#wing" transform="translate(374 50) scale(.7)" />
        <use href="#wing" transform="translate(553 136) scale(.62) rotate(6)" />
      </g>
      <path
        fill="#badbc5"
        d="M0 204q43-43 92-26 72-57 105-34l38 16 41-17c24-13 30-7 67 5 57-3 72-10 85-3l47 16c24 5 87-42 165-51v103H0"
      />
      <path fill="#8ac4af" d="M0 194q78-59 182-28t165 22l22 48H0M640 119c-84 6-84 59-193 67l193 33" />
      <path fill="#5aab98" d="M640 150q-32-14-57 12t-93 37l150 13" />
      <path d="M0 194H640V305H0z" fill="url(#sea)" />
      <path
        d="M119 223h63m-44 12h74m-10 16h20m62-41h57m183-1h43m-57 7h34"
        stroke="#fff9dc"
        stroke-linecap="round"
        opacity=".92"
        stroke-width="2"
      />
      <path d="M53 210q110 0 210 23T3 278" stroke="#fff5cf" stroke-width="4" />
      <g transform="translate(217 187)">
        <path d="M0 26h43l-9 5H8" fill="#367567" />
        <path d="M25 0v24H5" fill="#fffef0" />
        <path d="M28 6v18h12" fill="#f3a674" />
      </g>
      <path d="M640 170c-14 3-32 20-48 21s-24 19-28 19h76" fill="#327f6c" />
      <path d="M640 214C457 192 329 274 198 281Q90 270 0 278V338H640Z" fill="url(#sand)" />
      <path d="M0 227q122 1 199 46c40 15 90 18 153 20l-39 45H0" fill="#d2e6ae" />
      <path d="M24 338q163-62 320-78 93-19 193-10-160 11-264 88" fill="#faf0c8" />
      <path d="M187 338q58-59 308-84 94-2 145-23v107" fill="#76b793" />
      <path d="M499 236q15-24 34-7 8-24 55-11 11-41 52-28v113" fill="#388d72" />
      <g>
        <use href="#cypress" transform="translate(575 231) scale(.82 .8)" color="#1e7661" />
        <use href="#cypress" transform="translate(597 235) scale(1.3 1.65)" color="#206957" />
        <use href="#cypress" transform="translate(621 245) scale(.89 1.19)" color="#176550" />
      </g>
      <ellipse cx="474" cy="298" rx="120" ry="11" fill="#176554" opacity=".22" />
      <g class="letterbox">
        <path d="M388 203h27v98h-27z" fill="#e69d62" />
        <path d="M403 210h12v91h-12" fill="#ad6944" />
        <path d="M388 220h27v35l-27-12" fill="#995331" opacity=".55" />
        <path d="M373 217h108v8H373" fill="#754132" />
        <path d="M475 222l-61 47v-11l51-36" fill="#ad6944" />
        <path d="M313 215v-52q0-61 51-61h99q56 0 56 60v54" fill="url(#surface)" />
        <path d="M362 102h102q50 0 54 47H419c-18-32-19-40-57-47" fill="#5cc2a3" opacity=".4" />
        <path d="M374 102c22 6 36 27 36 52v60h9v-58c0-22-9-44-31-54" fill="#77d1ad" />
        <path d="M309 215v-58q0-53 50-53t49 53v58z" fill="#2c9277" />
        <path d="M317 211v-54c0-59 82-59 82 0v54" fill="#103f3b" />
        <path d="M406 208h113v10H406Z" fill="#114c40" />
        <path d="M334 154l54-13 10 45-75 29" fill="#ffc16c" />
        <path d="M265 215l14-83 106 18-11 62" fill="#f7ad69" />
        <path d="M279 132l42 48 64-30" stroke="#e28c4e" stroke-width="2" />
        <g transform="rotate(-9 320 180)">
          <rect x="248" y="146" width="124" height="75" rx="5" fill="url(#envelope)" />
          <path d="M251 221l51-44h19l48 44" fill="#fff6de" stroke="#efd8aa" stroke-width="1.5" />
          <path d="M248 150l55 39q6 5 12 0l57-40" fill="#fffef3" stroke="#dfcba4" stroke-width="1.5" />
          <circle cx="311" cy="185" r="9" fill="#ea7958" />
          <path d="m307 184 3 3 4-5" stroke="#ffd6a9" stroke-width="1.5" />
        </g>
        <path d="M233 210h166v8H249q-16 0-16-8" fill="#27765f" />
        <path d="M445 166V77h53l-8 15 8 15h-43v59" fill="#eb7456" />
        <path d="M445 77h5v85h-5" fill="#b5503a" opacity=".65" />
        <circle cx="450" cy="165" r="12" fill="#134d44" />
        <circle cx="450" cy="165" r="6" fill="#ffc484" />
        <circle cx="497" cy="194" r="2.3" fill="#9ad7b0" />
      </g>
      <path
        d="M260 338q5-29 46-27-13-40 41-8 5-43 27-26 18 9 15 36 5-21 25-16 17 2 21 24l22 17"
        fill="#38886c"
      />
      <path d="M476 338q-10-31 16-28 26-9 43 2-1-60 36-49-14-57 34-15-2-29 35-33v123" fill="#24705a" />
      <path d="M374 338q0-47 49-21 3-31 39-10 17-11 35 31M550 338q8-46 37-30 6-51 53-34v64" fill="#125947" />
      <g fill="#ffc071">
        <circle cx="310" cy="302" r="5" />
        <circle cx="327" cy="315" r="4" />
        <circle cx="349" cy="295" r="3" />
        <circle cx="549" cy="283" r="5" />
        <circle cx="565" cy="296" r="4" />
        <circle cx="580" cy="280" r="3" />
      </g>
      <path
        d="M48 211C140 214 263 111 200 99S143 180 260 111"
        stroke="#277b67"
        stroke-width="1.7"
        stroke-linecap="round"
        stroke-dasharray="4.3 7"
      />
      <g class="airplane">
        <path d="M223 99l83-25-37 47-10-17-16-1z" fill="#fff" />
        <path d="M243 103l63-29-47 30-7 17" fill="#307962" />
        <path d="M252 121l7-17 10 17-10-7" fill="#195748" />
      </g>
    </g>
  </svg>
</template>
