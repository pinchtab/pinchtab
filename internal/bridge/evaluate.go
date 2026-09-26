package bridge

import (
	"context"
	"encoding/json"

	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

// EvalDetail is what the RemoteObject says beyond its JSON value; Unserializable
// is the literal CDP could not encode ("NaN", "10n", "-0", "Infinity").
type EvalDetail struct {
	Type           string
	Subtype        string
	Description    string
	Unserializable string
}

func detailOf(obj *runtime.RemoteObject) EvalDetail {
	return EvalDetail{
		Type:           string(obj.Type),
		Subtype:        string(obj.Subtype),
		Description:    obj.Description,
		Unserializable: string(obj.UnserializableValue),
	}
}

func (b *Bridge) Evaluate(ctx context.Context, expression string, result any, opts EvalOpts) error {
	_, err := b.EvaluateDetail(ctx, expression, result, opts)
	return err
}

// EvaluateDetail runs expression and reports the returned RemoteObject's detail
// alongside decoding its value into result. The expression is evaluated WITHOUT
// returnByValue — the only mode under which CDP keeps subtype ("promise",
// "node") and description (returnByValue serialises the object and drops them)
// — and the value is read back from the same result: a primitive carries it
// inline, an object is serialised from its own handle via CallFunctionOn, which
// is byte-identical to a direct by-value return (a Promise serialises to {}) and
// never re-runs the expression. With AwaitPromise the resolved value is what is
// described and decoded.
func (b *Bridge) EvaluateDetail(ctx context.Context, expression string, result any, opts EvalOpts) (EvalDetail, error) {
	var detail EvalDetail
	err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		obj, exc, err := runtime.Evaluate(expression).WithAwaitPromise(opts.AwaitPromise).Do(ctx)
		if err != nil {
			return err
		}
		if exc != nil {
			return exc
		}
		detail = detailOf(obj)
		if result == nil {
			return nil
		}
		if len(obj.Value) > 0 || obj.ObjectID == "" {
			return decodeRemoteValue(obj, result)
		}
		value, _, cferr := runtime.CallFunctionOn("function(){return this;}").
			WithObjectID(obj.ObjectID).WithReturnByValue(true).Do(ctx)
		_ = runtime.ReleaseObject(obj.ObjectID).Do(ctx)
		if cferr != nil {
			return cferr
		}
		return decodeRemoteValue(value, result)
	}))
	return detail, err
}

// decodeRemoteValue unmarshals a RemoteObject's by-value JSON into result. An
// unserializable primitive decodes as its literal string; an absent value as
// JSON null (matching chromedp.Evaluate's decode).
func decodeRemoteValue(obj *runtime.RemoteObject, result any) error {
	if result == nil {
		return nil
	}
	value := obj.Value
	if obj.UnserializableValue != "" {
		value, _ = json.Marshal(string(obj.UnserializableValue))
	}
	if len(value) == 0 {
		value = []byte("null")
	}
	return json.Unmarshal(value, result)
}
