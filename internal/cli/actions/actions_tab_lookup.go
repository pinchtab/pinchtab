package actions

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/pinchtab/pinchtab/internal/cli/apiclient"
)

func resolveTabReference(client *http.Client, base, token, ref string) (string, error) {
	index, err := strconv.Atoi(ref)
	if err != nil {
		return ref, nil
	}
	if index < 1 {
		return "", fmt.Errorf("tab index %d out of range", index)
	}

	tabIDs, err := listTabIDs(client, base, token)
	if err != nil {
		return "", err
	}
	if index > len(tabIDs) {
		return "", fmt.Errorf("tab index %d out of range (1-%d)", index, len(tabIDs))
	}
	return tabIDs[index-1], nil
}

func listTabIDs(client *http.Client, base, token string) ([]string, error) {
	list, err := decodeTabList(apiclient.DoGetRaw(client, base, token, "/tabs", nil))
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(list.Tabs))
	for _, tab := range list.Tabs {
		if tab.ID != "" {
			ids = append(ids, tab.ID)
		}
	}
	return ids, nil
}
