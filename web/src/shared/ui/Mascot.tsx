// Decorations use the same round outlines as the room nodes.
export function Flower({ className = '' }: { className?: string }) {
  return (
    <svg aria-hidden className={'flower ' + className} viewBox="0 0 42 42">
      <path
        d="M13 12C12 -1 30 -1 29 12C41 7 46 25 33 26C41 37 23 45 21 33C17 45 1 37 9 26C-4 25 1 7 13 12Z"
        fill="currentColor"
        stroke="var(--outline)"
        strokeWidth="2"
        strokeLinejoin="round"
      />
      <circle cx="21" cy="21" r="4.5" fill="#fff1ad" stroke="var(--outline)" strokeWidth="1.5" />
    </svg>
  )
}

export function Mascot() {
  return (
    <div className="mascot" aria-hidden>
      <div className="frame">
        <img alt="" src="/mascot.png" fetchPriority="high" />
      </div>
      <svg
        className="trimmings"
        viewBox="0 0 460 460"
        stroke="var(--outline)"
        strokeWidth="2.4"
        strokeLinejoin="round"
        strokeLinecap="round"
      >
        <g fill="#fff1a7">
          <path d="M370 52Q374 73 389 76Q374 78 370 100Q367 79 351 76Q366 73 370 52Z" />
          <path d="M399 35Q400 47 410 49Q400 51 399 63Q396 51 388 49Q396 47 399 35Z" />
          <path d="M57 299Q60 317 73 320Q60 323 57 342Q53 323 41 320Q53 317 57 299Z" />
        </g>
        <g fill="#ffb6ce">
          <path d="M35 149C20 144 6 132 13 122Q22 113 29 124Q33 111 44 117C56 124 43 140 35 149Z" />
          <path d="M422 326C402 294 430 287 433 303C446 285 468 312 422 326Z" />
        </g>
        <g transform="translate(215 403) rotate(-5)">
          <path d="M7 1L-23 48L-32 32L-54 36L-19 -6M16 1L46 48L55 32L77 36L42 -6" fill="#ffc1d6" />
          <path
            d="M12 0C-35 -44 -58 -38 -54 -7C-63 25 -40 38 11 8C65 38 84 25 76 -7C81 -38 57 -44 12 0Z"
            fill="#ffb3cf"
          />
          <path d="M-25 -8L4 2L-23 9M50 -8L19 2L45 9" fill="#ff97bc" />
          <rect x="-2" y="-12" width="27" height="29" rx="10" fill="#ffd9e7" />
          <path
            d="M-45 -13Q-45 -24 -33 -21M66 -12Q67 -23 55 -21"
            strokeWidth="4"
            stroke="white"
            fill="none"
          />
        </g>
      </svg>
      <Flower className="blossom" />
      <Flower className="bluebell" />
    </div>
  )
}
