import { expect, it } from 'bun:test';
import {
  choiceLabel,
  groupModels,
  keepOptions,
  modelOptionsFor,
  shortModelName,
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

it('labels choices and keeps only valid options', () => {
  expect(
    choiceLabel(catalog, {
      model: 'anthropic/opus',
      options: { effort: 'high' },
    }),
  ).toBe('Opus · High');
  expect(choiceLabel(catalog, { model: '', options: {} }, 'Default')).toBe(
    'Default',
  );
  // Unknown options are shown as given while the model's options are unknown.
  expect(
    choiceLabel(catalog, { model: 'openai/gpt', options: { e: 'x' } }),
  ).toBe('GPT · x');
  expect(keepOptions(catalog, 'anthropic/opus', { effort: 'max' })).toEqual({});
  expect(keepOptions(catalog, 'openai/gpt', { effort: 'max' })).toEqual({
    effort: 'max',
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

it('shortens model names for the sidebar', () => {
  const c: ModelCatalog = {
    harness: 'x',
    source: 'harness',
    switchable: true,
    customModels: false,
    models: [
      { id: 'gemini-4-neon', name: 'Gemini 4 Neon', group: 'Gemini' },
      { id: 'gemini-3.8-flash', name: 'Gemini 3.8 Flash', group: 'Gemini' },
      { id: 'opus', name: 'Opus 5.5' },
      {
        id: 'default',
        name: 'Default (recommended)',
        description: 'Sonnet 5.5 · everyday tasks',
      },
      { id: 'plain', name: 'Default (recommended)' },
    ],
  };
  expect(shortModelName(c, 'gemini-4-neon')).toBe('Neon');
  expect(shortModelName(c, 'gemini-3.8-flash')).toBe('Flash');
  expect(shortModelName(c, 'opus')).toBe('Opus 5.5');
  expect(shortModelName(c, 'default')).toBe('Sonnet 5.5');
  expect(shortModelName(c, 'plain')).toBe('Default');
  expect(shortModelName(c, 'custom/x')).toBe('custom/x');
});
