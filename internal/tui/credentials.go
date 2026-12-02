package tui

import (
	"github.com/atotto/clipboard"
	"github.com/charmbracelet/bubbles/textinput"

	"github.com/dcorbell/s3m/internal/secretfile"
)

type credentialsModel struct {
	accessKeyID string
	secretKey   string
	username    string
	saved       bool
	savePath    string
	saveError   string
	saveErr     error // the failure behind saveError, for the details view
	revealed    bool
	captured    bool
	confirmExit bool
	editingPath bool
	pathInput   textinput.Model
	copyText    func(string) error
	message     string
	returnKeys  bool
}

func newCredentials(username, keyID, secret string) credentialsModel {
	input := textinput.New()
	input.CharLimit = 4096
	path, err := credentialPath(username, keyID)
	input.SetValue(path)
	c := credentialsModel{username: username, accessKeyID: keyID, secretKey: secret, pathInput: input, savePath: path, copyText: clipboard.WriteAll}
	if err != nil {
		c.saveError = errorLine(err)
	}
	return c
}

func credentialPath(username, keyID string) (string, error) {
	return secretfile.CredentialPath(username, keyID)
}

// saveCredentialsAt never overwrites a file or follows a symlink; see
// secretfile.SaveCredentials.
func saveCredentialsAt(path, username, keyID, secret string) error {
	return secretfile.SaveCredentials(path, username, keyID, secret)
}

func saveCredentialsToFile(username, keyID, secret string) (string, error) {
	path, err := credentialPath(username, keyID)
	if err != nil {
		return "", err
	}
	if err = saveCredentialsAt(path, username, keyID, secret); err != nil {
		return "", err
	}
	return path, nil
}
