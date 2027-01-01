package main

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
)

// enrollCommand prints a link that enrols a passkey with the name in the arguments.
func enrollCommand(args []string, out io.Writer) error {
	name, err := passkeyArgument("enroll", args)
	if err != nil {
		return err
	}
	data, err := readPasskeys()
	if err != nil {
		return err
	}
	if data.URL == "" {
		return errors.New("the public address is not known yet. Start the web page first: reeve web -url ADDRESS")
	}
	token, err := createEnrolmentLink(name)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "Open this link on the device. It works once, within %d minutes.\n\n%s%s#%s\n",
		int(linkLifetime.Minutes()), data.URL, enrolmentPath, token)
	return err
}

// passkeysCommand lists the passkeys.
func passkeysCommand(args []string, out io.Writer) error {
	if len(args) > 0 {
		return errors.New("usage: reeve passkeys")
	}
	data, err := readPasskeys()
	if err != nil {
		return err
	}
	if len(data.Passkeys) == 0 {
		_, err = fmt.Fprintln(out, "No passkeys.")
		return err
	}

	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "NAME\tENROLLED")
	for _, key := range data.Passkeys {
		_, _ = fmt.Fprintf(table, "%s\t%s\n", key.Name, key.EnrolledAt.Local().Format("2006-01-02 15:04"))
	}
	return table.Flush()
}

// revokeCommand removes the passkey with the name in the arguments.
func revokeCommand(args []string, out io.Writer) error {
	name, err := passkeyArgument("revoke", args)
	if err != nil {
		return err
	}
	if err := revokePasskey(name); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "The passkey %q no longer works.\n", name)
	return err
}

// passkeyArgument returns the only argument of a command, the name of a passkey.
func passkeyArgument(command string, args []string) (string, error) {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return "", fmt.Errorf("usage: reeve %s NAME", command)
	}
	return args[0], nil
}
