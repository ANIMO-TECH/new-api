import assert from 'node:assert/strict'
import { test } from 'node:test'

import { parseTiersFromExpr } from '../billing-expr'

test('applies a fixed multiplier to the prices of every tier', () => {
  const expression =
    '(len <= 272000 ? tier("standard", p * 0.50 + c * 2.50 + cr * 0.025 + cc * 0.625) : ' +
    'tier("long_context", p * 1.00 + c * 3.75 + cr * 0.05 + cc * 1.25)) * 0.5'

  const tiers = parseTiersFromExpr(expression)
  assert.deepEqual(
    tiers.map(
      ({
        label,
        inputPrice,
        outputPrice,
        cacheReadPrice,
        cacheCreatePrice,
      }) => ({
        label,
        inputPrice,
        outputPrice,
        cacheReadPrice,
        cacheCreatePrice,
      })
    ),
    [
      {
        label: 'standard',
        inputPrice: 0.25,
        outputPrice: 1.25,
        cacheReadPrice: 0.0125,
        cacheCreatePrice: 0.3125,
      },
      {
        label: 'long_context',
        inputPrice: 0.5,
        outputPrice: 1.875,
        cacheReadPrice: 0.025,
        cacheCreatePrice: 0.625,
      },
    ]
  )
  assert.deepEqual(tiers[0].conditions, [
    { var: 'len', op: '<=', value: 272000 },
  ])
})
