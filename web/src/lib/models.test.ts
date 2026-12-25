import { expect, it } from 'bun:test';
import {
  choiceLabel,
  groupModels,
  keepOptions,
  modelOptionsFor,
  type ModelCatalog,
} from './models';

const catalog: ModelCatalog = {
  harness: 'opencode',
  source: 'harness',
  switchable: true,
  customModels: true,
  models: [
    {
      id: 'anthropic/opus',
      name: 'Opus',
      group: 'Anthropic',
      options: [
        {
          id: 'effort',
          name: 'Effort',
          kind: 'effort',
          values: [
            { value: 'low', name: 'Low' },
            { value: 'high', name: 'High' },
          ],
        },
      ],
    },
    { id: 'openai/gpt', name: 'GPT', group: 'OpenAI' },
  ],
};

it('groups and filters models, every word must match', () => {
  expect(groupModels(catalog, '', '').map((g) => g.name)).toEqual([
    'Anthropic',
    'OpenAI',
  ]);
  expect(groupModels(catalog, 'openai g', '')[0].models[0].id).toBe(
    'openai/gpt',
  );
  expect(groupModels(catalog, 'opus openai', '')).toEqual([]);
  expect(groupModels(catalog, '', 'x/old')[0]).toMatchObject({
    name: 'Custom',
    models: [{ id: 'x/old' }],
  });
});

it('uses the harness levels of other models while a model is not described', () => {
  const withProvisional: ModelCatalog = {
    ...catalog,
    provisionalOptions: [
      {
        id: 'effort',
        name: 'Effort',
        kind: 'effort',
        values: [
          { value: 'low', name: 'Low' },
          { value: 'xhigh', name: 'Xhigh' },
        ],
      },
    ],
  };
  expect(modelOptionsFor(withProvisional, 'openai/gpt')).toMatchObject({
    provisional: true,
  });
  expect(modelOptionsFor(withProvisional, 'anthropic/opus')).toMatchObject({
    provisional: false,
  });
  expect(modelOptionsFor(withProvisional, '')).toBeUndefined();
  expect(
    choiceLabel(withProvisional, {
      model: 'openai/gpt',
      options: { effort: 'xhigh' },
    }),
  ).toBe('GPT · Extra High');
  expect(
    keepOptions(withProvisional, 'openai/gpt', { effort: 'xhigh', fast: 'on' }),
  ).toEqual({ effort: 'xhigh' });
  expect(keepOptions(withProvisional, 'openai/gpt', { effort: 'max' })).toEqual(
    {},
  );
});
